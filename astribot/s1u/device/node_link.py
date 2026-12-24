"""The power service's side of its Node (power_service.py): the watch of this one Node into ``power.node`` and the
claim file, the desired state followed (follow), the report written when it changes (tell), and a station operator's
one-shot commands (power, hold, pose stop), each checked against the Node instance it was issued for."""
import json
import re
import threading
import time
from http.client import HTTPException
from pathlib import Path

import kube
import repair
from convergence import DESIRED, LOOK_SECONDS
from host import maintenance
from pose import HOLD_SECONDS
from threads import vital

OPERATOR_PREFIX = "station.rlark.io/operator-command-"
OPERATOR_READY = "station.rlark.io/operator-power-pose"
OPERATOR_HOLD_READY = "station.rlark.io/operator-hold"
OPERATOR_HOLD_HANDLED = "station.rlark.io/operator-hold-handled"
OPERATOR_HOLD_REPORT = "station.rlark.io/operator-hold-report"
OPERATOR_POSE_HANDLED = "station.rlark.io/operator-pose-handled"
OPERATOR_POWER_APPLIED = "station.rlark.io/operator-power-applied"
OPERATOR_STOP_APPLIED = "station.rlark.io/operator-stop-applied"
ANNOTATION, STATE, WANTED, IN_FORCE = "rlark.io/power", "rlark.io/power-state", "rlark.io/robot-power", "rlark.io/power-desired"
CALL = "rlark.io/robot-call"
STATE_FILE = Path("/host/power-state")  # STATE for the node tuner's restart of a robot cut off from the API server
WANTED_POSE, POSE_STATE = "rlark.io/robot-pose", "rlark.io/pose-state"
WRITE_RETRY_SECONDS = 0.5  # the first wait after a write of the Node failed
RESTART, RESTARTED = "rlark.io/robot-restart", "rlark.io/power.restart"
OPERATOR_POSE_SECONDS = 45
SERVICE_SECONDS = 5.0  # after a failure of the vendor's service


def issued(metadata, kind):
    """The operator's ``kind`` label when it was issued for this Node instance, else ""."""
    labels, uid, key = metadata.get("labels", {}), metadata.get("uid"), OPERATOR_PREFIX + kind
    return labels.get(key, "") if uid and labels.get(key + "-uid") == uid else ""


def operator_command(metadata, kind, allowed):
    """(the operator's ``kind`` command "<action>.<ms>", its time in ms) issued for this Node instance, else ("", 0)."""
    command = re.fullmatch(r"([a-z]+)\.([0-9]{1,14})", issued(metadata, kind))
    if not command or command[1] not in allowed or int(command[2]) > (time.time() + 5) * 1000:
        return "", 0
    return command[0], int(command[2])


def operator_power(metadata, wanted):
    """The operator's power command when it is newer than ``wanted`` (the label WANTED; None before the Node was read)."""
    command, at = operator_command(metadata, "power", DESIRED)
    set_at = re.fullmatch(r"[^.]*\.([0-9]{1,14})", wanted or "")
    return command if at > (int(set_at[1]) if set_at else 0) else wanted


def operator_target(metadata):
    """Whether an operator may command the robot of this Node instance: an S1U its vendor does not hold."""
    labels = metadata.get("labels", {})
    return (bool(metadata.get("uid")) and not metadata.get("deletionTimestamp")
            and labels.get("rlark.io/robot-model") == "s1u" and labels.get("rlark.io/robot-holder") != "vendor")


def check_operator_power(metadata, wanted, verified):
    """The desired state: the operator's power command where it is newer than ``wanted``; None (no step) while the
    Node it was issued for may not be commanded or changed before the live re-read. ``verified``: the (uid, desired
    state) the last pass followed, not read again: it stays in force while the API server is away."""
    uid = metadata.get("uid")
    desired = operator_power(metadata, wanted)
    if desired == wanted:
        return wanted
    if (uid, desired) == verified:
        return desired if operator_target(metadata) else None
    live = kube.node_metadata(timeout=3)
    if not operator_target(live) or live.get("uid") != uid:
        return None
    return desired if operator_power(live, live.get("labels", {}).get(WANTED, "")) == desired else None


def operator_hold(pose, metadata):
    """An operator's hold-to-move ("<request>.<revision>.<deadline in ms>"): started once per request, its marker written
    first on the Node instance as watched (a conditional write), then kept only while renewed."""
    asked = re.fullmatch(r"([^.]{1,32})\.([0-9]{13})\.([0-9]|[0-9]{13})", issued(metadata, "hold"))
    request, revision, until = (asked[1], int(asked[2]), int(asked[3])) if asked else ("", 0, 0)
    remaining, commandable, held = until / 1000 - time.time(), operator_target(metadata), pose.movement.hold
    if held.request:
        return held.renew(request, revision, remaining, commandable)
    handled = metadata.get("annotations", {}).get(OPERATOR_HOLD_HANDLED) == "hold-" + request
    in_time = 0 < remaining <= HOLD_SECONDS + 0.1
    if not asked or not in_time or not commandable or handled:
        return
    kube.patch_node(dict(uid=metadata["uid"], resourceVersion=metadata["resourceVersion"],
                         annotations={OPERATOR_HOLD_HANDLED: "hold-" + request}), timeout=1)
    pose.hold(request, revision, until)


def operator_pose(pose, metadata):
    """An operator's pose stop, once: issued for this Node instance within OPERATOR_POSE_SECONDS."""
    command, at = operator_command(metadata, "pose", ("stop",))
    handled = metadata.get("annotations", {}).get(OPERATOR_POSE_HANDLED) == command
    late = time.time() * 1000 - at > OPERATOR_POSE_SECONDS * 1000
    if not command or late or handled or not operator_target(metadata):
        return
    # A conditional marker is recorded before the one-shot begins. A lost
    # reply must not start an untracked movement or replay a previous one.
    kube.patch_node(dict(resourceVersion=metadata["resourceVersion"], uid=metadata["uid"],
                         annotations={OPERATOR_POSE_HANDLED: command}), timeout=3)
    pose.stop()


def watch(power):
    """This robot's Node as the API server tells each change of it (kube.watch_node): its labels into ``power.node``,
    and the Run that holds the robot (the label CLAIM) into CLAIM_FILE for whatever drives the robot, within a moment
    of the change (Power.mirror); ``power.changed`` is set at each. While the API server is away both stay as last
    read: a claim ends at RLark, not here."""
    seen = power.node
    for kind, metadata in kube.watch_node("the Node is not watched, its claim and desired state stay as last read"):
        if kind not in ("ADDED", "MODIFIED", "DELETED"):
            continue
        if kind != "DELETED":
            seen.update(labels=metadata.get("labels", {}), annotations=metadata.get("annotations", {}))
            power.mirror()
        if kind == "DELETED" or metadata.get("deletionTimestamp") or not metadata.get("uid"):
            seen.pop("operator_node", None)
            seen.pop("uid", None)
        else:
            seen.update(operator_node=metadata, uid=metadata["uid"])
        power.changed.set()


def report(power, label, operator):
    """(labels, annotations) the Node is told (tell): the robot's state, why it does not converge, its pose and repair,
    and which of the operator's commands (``operator``: the Node instance as watched) took effect."""
    summary, state, pose = power.monitor.summary(), power.monitor.state(), power.pose
    repaired = power.repair.report()
    labels = {STATE: summary, IN_FORCE: power.desired, POSE_STATE: pose.state_name or None,
              repair.STATE: repaired["phase"]}
    annotations = {
        ANNOTATION: json.dumps(dict(
            desired=power.desired, used_by_a_run=power.used is not None, state=summary, waiting=power.convergence.waiting,
            recovered=power.convergence.recovered, errors=state["errors"] if summary == "fault" else [],
            warnings=state["warnings"], restart=power.restart.now, pose=pose.report, pose_waiting=pose.waiting,
            roll_call=pose.roll_call and pose.roll_call.snapshot())),
        repair.ANNOTATION: json.dumps(repaired, ensure_ascii=False)}
    if power.restart.now:  # never written empty: a restart is not forgotten at the Node either
        annotations[RESTARTED] = json.dumps(power.restart.now)
    if operator.get("uid"):
        labels[OPERATOR_READY] = labels[OPERATOR_HOLD_READY] = operator["uid"]
    return labels, dict(annotations, **operator_acknowledgements(pose, label, summary, operator))


def operator_acknowledgements(pose, label, summary, operator):
    """The annotations that say which of the operator's commands took effect."""
    acknowledged = {}
    if pose.hold_report:
        acknowledged[OPERATOR_HOLD_REPORT] = json.dumps(pose.hold_report)
    command, _ = operator_command(operator, "power", DESIRED)
    if command and label == command and summary == command.partition(".")[0]:
        acknowledged[OPERATOR_POWER_APPLIED] = command
    stopped = operator.get("annotations", {}).get(OPERATOR_POSE_HANDLED, "")
    if stopped.startswith("stop.") and not pose.moving:
        acknowledged[OPERATOR_STOP_APPLIED] = stopped
    return acknowledged


class Told:
    """The report follow last made for the Node; ``changed`` is set when tell has it to write."""

    def __init__(self):
        self.report, self.changed = None, threading.Event()


def follow(power):
    """At every change, and every LOOK_SECONDS: a restart asked for at RLark started, the desired state from the Node
    as last watched (the last one seen while the API server is away), one step towards it, and what the robot is, why
    it is not converging and the restart's progress reported when they change (tell)."""
    seen, told = power.node, Told()
    was_called, verified, said = False, None, None
    vital(watch, power)
    vital(tell, told)
    while True:
        operator, read = seen.get("operator_node", {}), "labels" in seen
        wanted = seen["labels"].get(WANTED, "") if read else power.label
        try:
            label = check_operator_power(operator, wanted, verified)
            if label is not None:
                verified = (operator.get("uid"), label)
        except (OSError, ValueError, KeyError, HTTPException) as error:
            print("cannot verify operator power: %s" % error, flush=True)
            label = None
        if read and RESTART in seen["annotations"]:
            power.restart.ask(json.loads(seen["annotations"][RESTART]))
        pause = converge(power, label)
        if read:
            was_called = follow_repair(power.repair, seen, was_called)
            follow_pose(power.pose, seen, operator)
        now = report(power, label, operator)
        state = now[0][STATE]
        if state != said:
            say_state(power, state)
            said = state
        if now != told.report:
            told.report = now
            told.changed.set()
        power.changed.wait(pause)
        power.changed.clear()


def converge(power, label):
    """One step towards the desired state ``label`` (None: not known or not verified, no step); the pause until the
    next look."""
    if label is None:
        power.convergence.waiting = ("the operator's power command is not verified" if "labels" in power.node else
                         "the Node has not been read: the desired state is not known")
        return LOOK_SECONDS
    try:
        # A session's bring_up holds the lock for minutes: what the step goes by is read after it.
        with power.lock:
            power.convergence.step(label, time.monotonic(), maintenance())
        return LOOK_SECONDS
    except Exception as error:  # the vendor's service is gone or failed: said, and tried again
        power.convergence.waiting = "vendor service failed: %s" % error
        return SERVICE_SECONDS


def follow_repair(pipeline, seen, was_called):
    """One look of the repair ``pipeline``, whose call ends too when the call button is pressed off at RLark; whether
    the button is on now."""
    called = seen["annotations"].get(CALL) == "true"
    if was_called and not called:
        pipeline.acknowledge()
    pipeline.tick(seen["labels"], seen["annotations"])
    return called


def follow_pose(pose, seen, operator):
    """The desired pose, and an operator's stop and hold-to-move."""
    pose.want(seen["labels"].get(WANTED_POSE, ""))
    try:
        operator_pose(pose, operator)
        operator_hold(pose, operator)
    except (OSError, ValueError, KeyError, HTTPException) as error:
        print("cannot verify operator pose: %s" % error, flush=True)


def say_state(power, state):
    """The robot's new ``state`` for the node tuner and in the log, with the vendor's codes that made it what it is."""
    kube.replace(str(STATE_FILE), state)
    errors = power.monitor.state()["errors"]
    codes = " (codes %s)" % ",".join(errors) if errors else ""
    print("%s state %s%s" % (time.strftime("%F %T"), state, codes), flush=True)


def tell(told):
    """The report (``told``) on the Node when it changes: on a thread of its own, so that a slow API server holds no step
    of the robot's up. A write that fails is tried again as kube.watch_node watches."""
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
