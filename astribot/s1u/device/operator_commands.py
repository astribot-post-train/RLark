"""A station operator's one-shot commands on the Node (power, hold, pose stop), each checked against the Node instance
it was issued for; node_link.follow runs them."""
import json
import re
import time

import kube
from desired_state import DESIRED, WANTED
from home_movement import HOLD_SECONDS

OPERATOR_READY = "station.rlark.io/operator-power-pose"
OPERATOR_HOLD_READY = "station.rlark.io/operator-hold"
OPERATOR_HOLD_HANDLED = "station.rlark.io/operator-hold-handled"
OPERATOR_HOLD_REPORT = "station.rlark.io/operator-hold-report"
OPERATOR_POSE_HANDLED = "station.rlark.io/operator-pose-handled"
OPERATOR_POWER_APPLIED = "station.rlark.io/operator-power-applied"
OPERATOR_STOP_APPLIED = "station.rlark.io/operator-stop-applied"
OPERATOR_POSE_SECONDS = 45


def command_of(metadata, kind, allowed):
    """(the operator's ``kind`` command "<action>.<ms>", its time in ms) issued for this Node instance, else ("", 0)."""
    command = re.fullmatch(r"([a-z]+)\.([0-9]{1,14})", kube.issued(metadata, kind))
    if not command or command[1] not in allowed or int(command[2]) > (time.time() + 5) * 1000:
        return "", 0
    return command[0], int(command[2])


def newer_power(metadata, wanted):
    """The operator's power command when it is newer than ``wanted`` (the label WANTED; None before the Node was
    read)."""
    command, at = command_of(metadata, "power", DESIRED)
    set_at = re.fullmatch(r"[^.]*\.([0-9]{1,14})", wanted or "")
    return command if at > (int(set_at[1]) if set_at else 0) else wanted


def verified_power(metadata, wanted, verified):
    """The desired state: the operator's power command where it is newer than ``wanted``; None (no step) while the
    Node it was issued for may not be commanded or changed before the live re-read. ``verified``: the (uid, desired
    state) the last pass followed, not read again: it stays in force while the API server is away."""
    uid = metadata.get("uid")
    desired = newer_power(metadata, wanted)
    if desired == wanted:
        return wanted
    if (uid, desired) == verified:
        return desired if kube.operator_target(metadata) else None
    live = kube.node_metadata(timeout=3)
    if not kube.operator_target(live) or live.get("uid") != uid:
        return None
    return desired if newer_power(live, live.get("labels", {}).get(WANTED, "")) == desired else None


def hold(pose, metadata):
    """An operator's hold-to-move ("<request>.<revision>.<deadline in ms>"): started once per request, its marker
    written first on the Node instance as watched (a conditional write), then kept only while renewed."""
    asked = re.fullmatch(r"([^.]{1,32})\.([0-9]{13})\.([0-9]|[0-9]{13})", kube.issued(metadata, "hold"))
    request, revision, until = (asked[1], int(asked[2]), int(asked[3])) if asked else ("", 0, 0)
    remaining, commandable, held = until / 1000 - time.time(), kube.operator_target(metadata), pose.mover.movement.hold
    if held.request:
        return held.renew(request, revision, remaining, commandable)
    handled = metadata.get("annotations", {}).get(OPERATOR_HOLD_HANDLED) == "hold-" + request
    in_time = 0 < remaining <= HOLD_SECONDS + 0.1
    if not asked or not in_time or not commandable or handled:
        return
    kube.patch_node(dict(uid=metadata["uid"], resourceVersion=metadata["resourceVersion"],
                         annotations={OPERATOR_HOLD_HANDLED: "hold-" + request}), timeout=1)
    pose.hold(request, revision, until)


def stop_pose(pose, metadata):
    """An operator's pose stop, once: issued for this Node instance within OPERATOR_POSE_SECONDS."""
    command, at = command_of(metadata, "pose", ("stop",))
    handled = metadata.get("annotations", {}).get(OPERATOR_POSE_HANDLED) == command
    late = time.time() * 1000 - at > OPERATOR_POSE_SECONDS * 1000
    if not command or late or handled or not kube.operator_target(metadata):
        return
    # Marked before it is done, by a conditional write: a lost reply must not replay it.
    kube.patch_node(dict(resourceVersion=metadata["resourceVersion"], uid=metadata["uid"],
                         annotations={OPERATOR_POSE_HANDLED: command}), timeout=3)
    pose.stop()


def report(pose, label, summary, operator):
    """(labels, annotations): the Node instance (``operator``) that may be commanded, the commands that took effect."""
    ready = dict.fromkeys((OPERATOR_READY, OPERATOR_HOLD_READY), operator["uid"]) if operator.get("uid") else {}
    acknowledged = {}
    if pose.mover.hold_report:
        acknowledged[OPERATOR_HOLD_REPORT] = json.dumps(pose.mover.hold_report)
    command, _ = command_of(operator, "power", DESIRED)
    if command and label == command and summary == command.partition(".")[0]:
        acknowledged[OPERATOR_POWER_APPLIED] = command
    stopped = operator.get("annotations", {}).get(OPERATOR_POSE_HANDLED, "")
    if stopped.startswith("stop.") and not pose.mover.moving:
        acknowledged[OPERATOR_STOP_APPLIED] = stopped
    return ready, acknowledged
