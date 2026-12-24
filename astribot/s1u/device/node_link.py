"""The power service's side of its Node (power_service.py): the watch of this one Node into ``Robot.node`` and the
claim file, the desired state and a station operator's commands (operator_commands.py) followed (follow), the report
written when it changes (tell)."""
import json
import threading
import time
from http.client import HTTPException
from pathlib import Path
from types import SimpleNamespace

import kube
import operator_commands
import repair
from convergence import LOOK_SECONDS
from desired_state import WANTED
from host import maintenance
from power import CALL
from threads import vital

ANNOTATION, STATE = "rlark.io/power", "rlark.io/power-state"
IN_FORCE = "rlark.io/power-desired"
STATE_FILE = Path("/host/power-state")  # STATE for the node tuner's restart of a robot cut off from the API server
WANTED_POSE, POSE_STATE = "rlark.io/robot-pose", "rlark.io/pose-state"
WRITE_RETRY_SECONDS = 0.5  # the first wait after a write of the Node failed
RESTART, RESTARTED = "rlark.io/robot-restart", "rlark.io/power.restart"
SERVICE_SECONDS = 5.0  # after a failure of the vendor's service


def watch(robot):
    """This robot's Node as the API server tells each change of it (kube.watch_node): its labels into ``robot.node``,
    and the Run that holds the robot (the label CLAIM) into CLAIM_FILE for whatever drives the robot, within a moment
    of the change (Robot.mirror); ``robot.changed`` is set at each. While the API server is away both stay as last
    read: a claim ends at RLark, not here."""
    node = robot.node
    for kind, metadata in kube.watch_node("the Node is not watched, its claim and desired state stay as last read"):
        if kind not in ("ADDED", "MODIFIED", "DELETED"):
            continue
        if kind != "DELETED":
            node.labels, node.annotations = metadata.get("labels", {}), metadata.get("annotations", {})
            node.read = True
            robot.mirror()
        node.metadata = {} if kind == "DELETED" or metadata.get("deletionTimestamp") else metadata
        robot.changed.set()


def report(power, label, operator):
    """(labels, annotations) the Node is told (tell): the robot's state, why it does not converge, its pose and repair,
    and which of the operator's commands (``operator``: the Node instance as watched) took effect."""
    robot, pose = power.robot, power.pose
    summary, state = robot.monitor.summary(), robot.monitor.state()
    repaired = power.repair.record.report()
    labels = {STATE: summary, IN_FORCE: robot.desired.state, POSE_STATE: pose.home.state or None,
              repair.STATE: repaired["phase"]}
    annotations = {
        ANNOTATION: json.dumps(dict(
            desired=robot.desired.state, used_by_a_run=robot.desired.used is not None, state=summary,
            waiting=power.convergence.waiting, recovered=power.convergence.recovered,
            errors=state["errors"] if summary == "fault" else [], last_errors=power.convergence.fell_on,
            warnings=state["warnings"], restart=power.restart.now, pose=pose.mover.report,
            pose_waiting=pose.home.waiting, roll_call=power.roll_call.snapshot())),
        repair.ANNOTATION: json.dumps(repaired, ensure_ascii=False)}
    if power.restart.now:  # never written empty: a restart is not forgotten at the Node either
        annotations[RESTARTED] = json.dumps(power.restart.now)
    ready, acknowledged = operator_commands.report(pose, label, summary, operator)
    return dict(labels, **ready), dict(annotations, **acknowledged)


def follow(power):
    """At every change, and every LOOK_SECONDS: a restart asked for at RLark started, the desired state from the Node
    as last watched (the last one seen while the API server is away), one step towards it, and what the robot is, why
    it is not converging and the restart's progress reported when they change (tell)."""
    robot, node, told = power.robot, power.robot.node, SimpleNamespace(report=None, changed=threading.Event())
    was_called, verified, said = False, None, None
    vital(watch, robot)
    vital(tell, told)
    while True:
        operator, read = node.metadata, node.read
        wanted = node.labels.get(WANTED, "") if read else robot.desired.label
        try:
            label = operator_commands.verified_power(operator, wanted, verified)
            if label is not None:
                verified = (operator.get("uid"), label)
        except (OSError, ValueError, KeyError, HTTPException) as error:
            print("cannot verify operator power: %s" % error, flush=True)
            label = None
        if RESTART in node.annotations:
            power.restart.ask(json.loads(node.annotations[RESTART]))
        pause = converge(power, label)
        if read:
            was_called = follow_repair(power.repair, node, was_called)
            follow_pose(power.pose, node, operator)
        now = report(power, label, operator)
        state = now[0][STATE]
        if state != said:
            say_state(robot.monitor, state)
            said = state
        if now != told.report:
            told.report = now
            told.changed.set()
        robot.changed.wait(pause)
        robot.changed.clear()


def converge(power, label):
    """One step towards the desired state ``label`` (None: not known or not verified, no step); the pause until the
    next look."""
    if label is None:
        power.convergence.fell_on = []
        power.convergence.waiting = ("the operator's power command is not verified" if power.robot.node.read else
                                     "the Node has not been read: the desired state is not known")
        return LOOK_SECONDS
    try:
        # A session's bring_up holds the lock for minutes: what the step goes by is read after it.
        with power.robot.lock:
            power.convergence.step(label, time.monotonic(), maintenance())
        return LOOK_SECONDS
    except Exception as error:  # the vendor's service is gone or failed: said, and tried again
        power.convergence.waiting = "vendor service failed: %s" % error
        return SERVICE_SECONDS


def follow_repair(pipeline, node, was_called):
    """One look of the repair ``pipeline``, whose call ends too when the call button is pressed off at RLark; whether
    the button is on now."""
    called = node.annotations.get(CALL) == "true"
    if was_called and not called:
        pipeline.acknowledge()
    pipeline.tick(node.labels, node.annotations)
    return called


def follow_pose(pose, node, operator):
    pose.want(node.labels.get(WANTED_POSE, ""))
    try:
        operator_commands.stop_pose(pose, operator)
        operator_commands.hold(pose, operator)
    except (OSError, ValueError, KeyError, HTTPException) as error:
        print("cannot verify operator pose: %s" % error, flush=True)


def say_state(monitor, state):
    """The robot's new ``state`` for the node tuner and in the log, with the vendor's codes that made it what it is."""
    kube.replace(str(STATE_FILE), state)
    errors = monitor.state()["errors"]
    codes = " (codes %s)" % ",".join(errors) if errors else ""
    kube.say("state %s%s" % (state, codes))


def tell(told):
    """The report (``told``) on the Node when it changes: on a thread of its own, so that a slow API server holds no
    step of the robot's up. A write that fails is tried again as kube.watch_node watches."""
    published, pause = None, WRITE_RETRY_SECONDS
    while True:
        told.changed.wait()
        told.changed.clear()
        now = told.report
        if now == published:
            continue
        labels, annotations = now
        try:
            kube.patch_node(dict(labels=labels, annotations=annotations))
            published, pause = now, WRITE_RETRY_SECONDS
        except OSError as error:
            print("the Node is not written: %s" % error, flush=True)
            time.sleep(pause)
            pause = min(pause * 2, 5.0)
            told.changed.set()
