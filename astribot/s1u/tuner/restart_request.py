"""The restart a person asks for: the label REQUEST, set on the robot's node object in RLark, whose label sync brings it
here, or the station operator's command, which is of one Node instance, expires and is tried once. What became of it is
the request's record on the Node (maintenance.REQUESTED, OPERATOR_RESTART_STATE)."""
import re
import time
from typing import NamedTuple, Optional

import kube
import maintenance
from maintenance import OPERATOR_RESTART_STATE, POWER_STATE, REQUESTED, Work

REQUEST = "rlark.io/restart-request"
OPERATOR_REQUEST = "station.rlark.io/operator-command-restart"
OPERATOR_RESTART = "station.rlark.io/operator-restart"
OPERATOR_COMPLETED = "station.rlark.io/operator-restart-completed"
OPERATOR_EXPIRED = "station.rlark.io/operator-restart-expired"
OPERATOR_SECONDS = 125  # an operator's request expires no later than this after it is looked at


class Answer(NamedTuple):
    """What a pass makes of the restart a person asks for."""
    record: dict  # the request's record from now on
    work: Optional[Work] = None
    note: str = ""  # why it gives no work, for the report
    expired: str = ""  # an operator's request that ran out before it was tried


def operator_restart(metadata, live_at=None):
    """The operator's restart request issued for this Node instance (and unexpired at ``live_at`` if given), or ''."""
    if not metadata.get("uid") or metadata.get("deletionTimestamp"):  # a watch's ERROR event is of no Node
        return ""
    labels = metadata.get("labels", {})
    request = labels.get(OPERATOR_REQUEST, "")
    for_this_node = labels.get(OPERATOR_REQUEST + "-uid") == metadata["uid"]
    ours = labels.get("rlark.io/robot-model") == "s1u" and labels.get("rlark.io/robot-holder") != "vendor"
    if not for_this_node or not ours or not re.fullmatch("operator-[0-9a-f]{20}", request):
        return ""
    if live_at is not None:
        expires = labels.get(OPERATOR_REQUEST + "-expires", "")
        if not re.fullmatch("[0-9]{1,11}", expires) or not live_at < int(expires) <= live_at + OPERATOR_SECONDS:
            return ""
    return request


def restart_request(labels, metadata, records):
    """(the restart a person asks for, the annotation of its record): the label REQUEST, or an operator's command
    while there is none or it is done or failed."""
    request, operator = labels.get(REQUEST), operator_restart(metadata)
    asked = records[REQUESTED]
    over = asked.get("profile") == request and ("done" in asked or "failed" in asked)
    return (operator, OPERATOR_RESTART_STATE) if operator and (not request or over) else (request, REQUESTED)


def answer(seen):
    """The Answer to the restart a person asks for: work only where the node profile holds, or wants just kubelet
    restarted."""
    request, asked = seen.request, seen.records[seen.request_record]
    if not request:
        return Answer(asked)
    tried, by_operator = asked.get("profile") == request, seen.request_record == OPERATOR_RESTART_STATE
    if tried and "was" in asked and asked["was"] != maintenance.running(asked["kind"]):
        done = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(seen.now))
        return Answer(asked if "done" in asked else dict(asked, done=done))
    if tried and "failed" in asked:
        return Answer(asked)  # over: people were told so, and a restart later on would surprise them
    if by_operator and not operator_restart(seen.metadata, seen.now):
        return Answer(asked, note=f"operator restart {request} expired; ", expired="" if tried else request)
    if by_operator and tried:
        return Answer(asked, note=f"operator restart {request} is awaiting a boot observation; ")
    if seen.value not in ("ok", "kubelet-restart-required"):
        refused = dict(profile=request, failed="refused, the node profile does not hold: " + seen.report[:300])
        return Answer(asked if by_operator or tried else refused,
                      note=f"restart request {request} refused, the node profile does not hold; ")
    # A profile that wants only kubelet restarted gets only that: a whole restart would lower the robot for nothing.
    kind, what = ("host", "the robot") if seen.value == "ok" else ("kubelet", "kubelet")
    return Answer(asked, Work(kind, "request %s" % request, "restarting %s on request %s" % (what, request),
                              seen.request_record, request))


def failed(asked, request, why):
    """The record of the ``request`` whose restart failed: a person asks again, it is not begun again by itself."""
    return dict(asked if asked.get("profile") == request else {}, profile=request, failed=why)


def operator_claim(work, uid):
    """The Node read anew where the operator's request still stands on it, whose resourceVersion the attempt's record is
    then written against, or None: an operator's restart is one-shot."""
    live = kube.node_metadata()
    if (live.get("uid") != uid or operator_restart(live, time.time()) != work.key
            or live.get("labels", {}).get(POWER_STATE) in ("estop", "fault")):
        return None
    return live


def operator_labels(seen, expired):
    """What the station operator reads: the Node instance it may ask of, its request that is done, one that expired."""
    labels = {OPERATOR_RESTART: seen.metadata["uid"]}
    request, record = operator_restart(seen.metadata), seen.records[OPERATOR_RESTART_STATE]
    if request and record.get("profile") == request and "done" in record:
        labels[OPERATOR_COMPLETED] = request
    if expired:
        labels[OPERATOR_EXPIRED] = expired
    return labels
