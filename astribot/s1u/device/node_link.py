"""The power service's side of its Node (power_service.py): the watch of this one Node into ``power.node`` and the
claim file, the desired state followed (follow), the report written when it changes (tell), and a station operator's
one-shot commands (power, hold, pose stop), each checked against the Node instance it was issued for."""
import json
import threading
import time
from http.client import HTTPException
from pathlib import Path

import kube
import repair
from power import DESIRED, LOOK_SECONDS, maintenance
from threads import vital

OPERATOR_PREFIX = "station.rlark.io/operator-command-"
OPERATOR_READY = "station.rlark.io/operator-power-pose"
OPERATOR_HOLD_READY = "station.rlark.io/operator-hold"
OPERATOR_HOLD_HANDLED = "station.rlark.io/operator-hold-handled"
OPERATOR_HOLD_REPORT = "station.rlark.io/operator-hold-report"
OPERATOR_POSE_HANDLED = "station.rlark.io/operator-pose-handled"
ANNOTATION, STATE, WANTED, IN_FORCE = "rlark.io/power", "rlark.io/power-state", "rlark.io/robot-power", "rlark.io/power-desired"
CALL = "rlark.io/robot-call"
STATE_FILE = Path("/host/power-state")  # STATE for the node tuner's restart of a robot cut off from the API server
WANTED_POSE, POSE_STATE = "rlark.io/robot-pose", "rlark.io/pose-state"
WRITE_RETRY_SECONDS = 0.5  # the first wait after a write of the Node failed
RESTART, RESTARTED = "rlark.io/robot-restart", "rlark.io/power.restart"
SERVICE_SECONDS = 5.0  # after a failure of the vendor's service


def operator_value(labels, uid, kind, allowed):
    """(the operator's ``kind`` command, its time in ms) when issued for the Node instance ``uid``, else ("", 0)."""
    key = OPERATOR_PREFIX + kind
    if not uid or labels.get(key + "-uid") != uid:
        return "", 0
    value = labels.get(key, "")
    action, _, at = value.partition(".")
    if action not in allowed or not at.isdecimal() or len(at) > 14:
        return "", 0
    timestamp = int(at)
    if timestamp > (time.time() + 5) * 1000:
        return "", 0
    return value, timestamp


def operator_power(labels, uid, legacy):
    """The operator's power command when it is newer than ``legacy`` (the label WANTED; None before the Node was read)."""
    value, timestamp = operator_value(labels, uid, "power", DESIRED)
    _, _, old_timestamp = (legacy or "").partition(".")
    old = int(old_timestamp) if old_timestamp.isdecimal() and len(old_timestamp) <= 14 else 0
    return value if timestamp > old else legacy


def operator_target(metadata):
    """Whether an operator may command the robot of this Node instance: an S1U its vendor does not hold."""
    labels = metadata.get("labels", {})
    return (bool(metadata.get("uid")) and not metadata.get("deletionTimestamp")
            and labels.get("rlark.io/robot-model") == "s1u" and labels.get("rlark.io/robot-holder") != "vendor")


def check_operator_power(metadata, legacy, verified):
    """The desired state: the operator's power command where it is newer than ``legacy``; None (no step) while the
    Node it was issued for may not be commanded or changed before the live re-read. ``verified``: the (uid, desired
    state) the last pass followed, not read again: it stays in force while the API server is away."""
    uid = metadata.get("uid")
    desired = operator_power(metadata.get("labels", {}), uid, legacy)
    if desired == legacy:
        return legacy
    if (uid, desired) == verified:
        return desired if operator_target(metadata) else None
    live = kube.node_metadata(timeout=3)
    if not operator_target(live) or live.get("uid") != uid:
        return None
    live_labels = live.get("labels", {})
    return desired if operator_power(live_labels, uid, live_labels.get(WANTED, "")) == desired else None


def held_pose(labels, uid):
    """(request, revision, deadline in ms) of the operator's hold-to-move issued for ``uid``, or ("", 0, 0)."""
    label = OPERATOR_PREFIX + "hold"
    request, _, times = labels.get(label, "").partition(".")
    revision, _, deadline = times.partition(".")
    if (not uid or labels.get(label + "-uid") != uid or not request or len(request) > 32
            or len(revision) != 13 or not revision.isdecimal()
            or not deadline.isdecimal() or len(deadline) not in (1, 13)):
        return "", 0, 0
    return request, int(revision), int(deadline)


def operator_hold(pose, metadata):
    """An operator's hold-to-move: started once per request, its marker written first on the Node instance as
    watched (a conditional write), then kept only while renewed."""
    uid = metadata.get("uid")
    request, revision, until = held_pose(metadata.get("labels", {}), uid)
    remaining = until / 1000 - time.time()
    if pose.operator_hold_id:
        return pose.renew_hold(request, revision, remaining, operator_target(metadata))
    if (not request or not 0 < remaining <= 3.1 or not operator_target(metadata)
            or metadata.get("annotations", {}).get(OPERATOR_HOLD_HANDLED) == "hold-" + request):
        return
    kube.patch_node(dict(uid=uid, resourceVersion=metadata["resourceVersion"],
                         annotations={OPERATOR_HOLD_HANDLED: "hold-" + request}), timeout=1)
    pose.hold(request, revision, until)


def operator_pose(pose, metadata):
    """An operator's pose stop, once: issued for this Node instance within 45 s."""
    value, at = operator_value(metadata.get("labels", {}), metadata.get("uid"), "pose", ("stop",))
    if (not value or time.time() * 1000 - at > 45000 or not operator_target(metadata)
            or metadata.get("annotations", {}).get(OPERATOR_POSE_HANDLED) == value):
        return
    # A conditional marker is recorded before the one-shot begins. A lost
    # reply must not start an untracked movement or replay a previous one.
    kube.patch_node(dict(resourceVersion=metadata["resourceVersion"], uid=metadata["uid"],
                         annotations={OPERATOR_POSE_HANDLED: value}), timeout=3)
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
        if kind != "DELETED" and metadata.get("uid") and not metadata.get("deletionTimestamp"):
            seen.update(operator_node=metadata, uid=metadata["uid"])
        else:
            seen.pop("operator_node", None)
            seen.pop("uid", None)
        if kind != "DELETED":
            power.mirror()
        power.changed.set()


def report(power, label, operator):
    """What the Node is told (tell): the robot's state, why it does not converge, its pose and repair, and which of
    the operator's commands (``operator``: the Node instance as watched) took effect."""
    summary, state, pose = power.summary(), power.state(), power.pose
    uid = operator.get("uid")
    active, _ = operator_value(operator.get("labels", {}), uid, "power", DESIRED)
    stop_seen = operator.get("annotations", {}).get(OPERATOR_POSE_HANDLED, "")
    annotation = dict(desired=power.desired, used_by_a_run=power.used is not None, state=summary, waiting=power.waiting,
                      recovered=power.recovered, errors=state["errors"] if summary == "fault" else [],
                      warnings=state["warnings"], restart=power.restart, pose=None, pose_waiting=None, roll_call=None)
    if pose:
        annotation.update(pose=pose.report, pose_waiting=pose.waiting, roll_call=pose.roll_call and pose.roll_call.snapshot())
    return dict(state=summary, desired=power.desired, annotation=json.dumps(annotation),
                repair=power.repair and json.dumps(power.repair.report(), ensure_ascii=False),
                pose_state=pose.state_name if pose else "", operator_uid=uid,
                hold_report=pose and pose.operator_hold_report,
                power_applied=active if active and label == active and summary == active.partition(".")[0] else "",
                stop_applied=stop_seen if pose and not pose.moving and stop_seen.startswith("stop.") else "")


def follow(power):
    """At every change, and every LOOK_SECONDS: a restart asked for at RLark started, the desired state from the Node
    as last watched (the last one seen while the API server is away), one step towards it, and what the robot is, why
    it is not converging and the restart's progress reported when they change (tell)."""
    seen, told, reported = power.node, [None], threading.Event()
    was_called, verified = False, None
    vital(watch, power)
    vital(tell, power, told, reported)
    while True:
        operator = seen.get("operator_node", {})
        legacy = seen["labels"].get(WANTED, "") if "labels" in seen else power.label
        try:
            label = check_operator_power(operator, legacy, verified)
            if label is not None:
                verified = (operator.get("uid"), label)
        except (OSError, ValueError, KeyError, HTTPException) as error:
            print("cannot verify operator power: %s" % error, flush=True)
            label = None
        if "annotations" in seen and RESTART in seen["annotations"]:
            power.restart_step(json.loads(seen["annotations"][RESTART]))
        try:
            if label is not None:
                # A session's bring_up holds the lock for minutes: what the step goes by is read after it.
                with power.lock:
                    power.converge(label, time.monotonic(), maintenance())
            pause = LOOK_SECONDS
        except Exception as error:  # the vendor's service is gone or failed: said, and tried again
            power.waiting, pause = "vendor service failed: %s" % error, SERVICE_SECONDS
        if power.repair and "labels" in seen:
            # The call button pressed off at RLark ends the pipeline's call too.
            called = seen["annotations"].get(CALL) == "true"
            if was_called and not called:
                power.repair.acknowledge()
            was_called = called
            power.repair.tick(seen["labels"], seen["annotations"])
        if power.pose and "labels" in seen:
            power.pose.want(seen["labels"].get(WANTED_POSE, ""))
            try:
                operator_pose(power.pose, operator)
                operator_hold(power.pose, operator)
            except (OSError, ValueError, KeyError, HTTPException) as error:
                print("cannot verify operator pose: %s" % error, flush=True)
        now = report(power, label, operator)
        if now != told[0]:
            if told[0] is None or now["state"] != told[0]["state"]:
                STATE_FILE.with_suffix(".new").write_text(now["state"])
                STATE_FILE.with_suffix(".new").replace(STATE_FILE)
                # Which of the vendor's codes made the state what it is: a fault or an emergency stop names them.
                errors = power.state()["errors"]
                print("%s state %s%s" % (time.strftime("%F %T"), now["state"], " (codes %s)" % ",".join(errors) if errors else ""),
                      flush=True)
            told[0] = now
            reported.set()
        power.changed.wait(pause)
        power.changed.clear()


def tell(power, told, reported):
    """The report (``told``) on the Node when it changes (``reported``): on a thread of its own, so that a slow API
    server holds no step of the robot's up. A write that fails is tried again as kube.watch_node watches."""
    published, pause = None, WRITE_RETRY_SECONDS
    while True:
        reported.wait()
        reported.clear()
        now = told[0]
        if now == published:
            continue
        annotations = {ANNOTATION: now["annotation"]}
        if power.restart:  # never written empty: a restart is not forgotten at the Node either
            annotations[RESTARTED] = json.dumps(power.restart)
        labels = {STATE: now["state"], IN_FORCE: now["desired"], POSE_STATE: now["pose_state"] or None}
        if now["operator_uid"]:
            labels[OPERATOR_READY] = labels[OPERATOR_HOLD_READY] = now["operator_uid"]
        if now["hold_report"]:
            annotations[OPERATOR_HOLD_REPORT] = json.dumps(now["hold_report"])
        if now["power_applied"]:
            annotations["station.rlark.io/operator-power-applied"] = now["power_applied"]
        if now["stop_applied"]:
            annotations["station.rlark.io/operator-stop-applied"] = now["stop_applied"]
        if now["repair"]:
            annotations[repair.ANNOTATION], labels[repair.STATE] = now["repair"], json.loads(now["repair"])["phase"]
        try:
            kube.patch_node(dict(labels=labels, annotations=annotations))
            published, pause = now, WRITE_RETRY_SECONDS
        except OSError as error:
            print("the Node is not written: %s" % error, flush=True)
            time.sleep(pause)
            pause = min(pause * 2, 5.0)
            reported.set()
