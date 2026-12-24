"""The node tuner of the Addon s1u-robot, on every S1U robot x86; the whole description is astribot/docs/s1u-robot.md.
Standard library only (any image with python3, bash and nsenter). Usage: node_tuner.py [--once]

- node_profile.sh install once, then apply and status every minute, in the host's namespaces; the result on the Node:
  label rlark.io/node-profile-state = ok | drift | kubelet-restart-required, annotation rlark.io/node-profile-report;
- one maintenance at a time, under a lease on the host (/run/rlark/s1u/maintenance) that the power service follows
  (power.py: the robot lowered to CEILING[kind] and kept from sessions, then brought back to its desired state): the
  kubelet restart the profile needs (S1U_NODE_REBOOT idle), a restart a person asks for (labels rlark.io/restart-request
  and station.rlark.io/operator-command-restart), the Orin container's switch of a payload, the jump of the clock.
  None waits for a Run; none begins under an emergency stop or a fault, and with S1U_NODE_POWER_OFF attended an
  operator's restart of a powered robot waits for a person. Where it stands: label rlark.io/maintenance-state,
  annotations rlark.io/maintenance and rlark.io/node-profile-restart (each restart's attempts); S1U_NODE_ROLLOUT
  paused holds every maintenance;
- the robot's restart the host's station-gateway asks for when the site is gone for minutes (relink);
- the node's conformance to the S1U specification (node_spec.py), its body, images, ssh keys and self-check, and
  /run/rlark/s1u/robot.json, which starts the device layer.

With S1U_NODE_WANTED removed it takes the profile back instead (node_profile.sh uninstall)."""
import glob
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from http.client import HTTPException
from typing import NamedTuple, Optional

import node_spec

SOURCE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.dirname(SOURCE))  # kube.py, beside this directory
import kube  # noqa: E402

HOST = "/host"  # the host's /run/rlark/s1u
INSTALL_SPEC, INSTALL_STATE = "rlark.io/node-install-spec", "rlark.io/node-install-state"
READER = ThreadPoolExecutor(1)
ON_HOST = "/run/rlark/s1u"
# What node_profile.sh install takes from beside itself, itself included.
HOST_FILES = ("node_profile.sh", "node_profile.env", "bodies.json", "host_cpus.py", "boot_report.py",
              "rlark-s1u-profile.service", "rlark-s1u-boot-report.service")
STATE, REPORT = "rlark.io/node-profile-state", "rlark.io/node-profile-report"
BOOT = "rlark.io/boot-report"
CATEGORY = "rlark.io/node-category"
RESTART = "rlark.io/node-profile-restart"
# A restart on request: the label is the request (set on the robot's node object in RLark, whose label sync brings it
# here), the annotation what became of it: {"profile": the request, "was": the boot it was asked in, "at", "attempts",
# "said", "done": when the host booted after it, "failed": why it was refused or given up, and is not tried again}.
REQUEST, REQUESTED = "rlark.io/restart-request", "rlark.io/restart-request-state"
OPERATOR_REQUEST = "station.rlark.io/operator-command-restart"
OPERATOR_RESTART = "station.rlark.io/operator-restart"
OPERATOR_COMPLETED = "station.rlark.io/operator-restart-completed"
OPERATOR_EXPIRED = "station.rlark.io/operator-restart-expired"
OPERATOR_RESTART_STATE = "station.rlark.io/operator-restart-state"
# Where the robot is with the image it runs, {"change": the image, "state": done | acting | paused | failed, "since",
# "why"}; the label repeats the state.
ROLLOUT, ROLLOUT_STATE = "rlark.io/rollout", "rlark.io/rollout-state"
ATTEMPTS, RESTART_SECONDS = 3, 300  # tries of a restart that does not happen, and how long one may take
UNDER_WAY = "its restart was asked for"  # restart's word for an attempt that may still happen
# A maintenance (the module's words): where the robot is with it on its Node, and what each kind lowers the robot to
# while its lease is held (the power service's desired states).
MAINTENANCE, MAINTENANCE_STATE = "rlark.io/maintenance", "rlark.io/maintenance-state"
CEILING = {"host": "off", "kubelet": "powered", "payload": "ready", "clock": "powered"}
STEP_SECONDS = 0.1  # clock/clock.py's: a clock this far off the site's is jumped, its driver stopped
CLOCK_SECONDS = 120  # the clock is jumped within this long of the driver's stop (it measures every 16 s)
OPERATOR_SECONDS = 125  # an operator's request expires no later than this after it is looked at
LEASE_SECONDS = 600  # a lease this container has not renewed for this long is over: the tuner is gone
LOWER_SECONDS, LOWER_PASS_SECONDS = 300, 90  # the robot comes down within this long; waited for in one pass
PAYLOAD_SECONDS = 600  # the Orin container switches its payloads within this long
FAILED_SECONDS = 3600  # a maintenance nobody asked for that failed short of its restart is begun again this long after
POWER_STATE, ORIN_ALL = "rlark.io/power-state", "s1u.rlark.io/orin"  # the power service's and the Orin container's
SERIAL, PARAMETERS = "rlark.io/body-serial", "s1u.rlark.io/body-parameters"
# The images this robot's Pod runs (RLark's and the device layer's), for the console's card.
IMAGES = "rlark.io/images"
ROBOT, BODY = "rlark.io/robot-id", "rlark.io/robot-body"
SELF_CHECK_STATE, SELF_CHECK = "rlark.io/self-check-state", "rlark.io/self-check"
# People's keys from RLark's SSH key page (the job secret robot-ssh-keys, mounted here; none mounted: none placed), and
# what this x86 is known by (node_profile.sh ssh-keys) for the console's SSH key page and people's known_hosts.
SSH_KEYS, SSH_KEYS_ANNOTATION = "/ssh-keys/authorized_keys", "rlark.io/ssh-keys"
KUBELET_CONFIG = "/proc/1/root/etc/kubernetes/kubelet.conf"  # the host's (this Pod is in its PID namespace)
LINK_FILE = "/proc/1/root/var/lib/station/wg/link.json"  # the host's station-gateway's (this Pod is in its PID namespace)
AWAY = (OSError, HTTPException)  # the API server is not reached, or its answer was cut in the middle
RESTART_OWNER = os.path.join(os.path.dirname(LINK_FILE), "restart-owner")  # read by the gateway: who carries out its restart


class Work(NamedTuple):
    """A maintenance the robot needs."""
    kind: str  # of CEILING
    of: str  # what tells this maintenance from another
    why: str
    record: str = ""  # a restart's: the annotation of its attempts, and
    key: str = ""  # what it is for (the profile, the request)


class Step(NamedTuple):
    """Where the robot is with its work."""
    where: str = "none"  # none | waiting | lowering | acting | failed
    why: str = ""
    attempt: Optional[dict] = None  # the record of the restart to make now
    retry: Optional[float] = None  # when what failed is begun again


class Seen(NamedTuple):
    """What a pass found of the robot."""
    value: str  # the node profile's state and report
    report: str
    metadata: dict  # the Node's
    records: dict  # each restart's record by its annotation; what this pass finds of one is set here and published
    request: Optional[str]  # the restart a person asks for, and the annotation of its record
    request_record: str
    profile: str  # the digest of the node profile and its specification
    source: str  # the site's time source
    now: float

    @property
    def labels(self):
        return self.metadata.get("labels", {})

    @property
    def annotations(self):
        return self.metadata.get("annotations", {})


def read_json(path):
    """What the JSON file ``path`` holds, {} where there is none."""
    return json.load(open(path)) if os.path.exists(path) else {}


def keep_api_server():
    """The API server of this robot's kubelet, for every container of the robot that mounts /host (kube.api_server)."""
    kube.replace(f"{HOST}/api-server", re.search(r"server:\s*https://(\S+)", open(KUBELET_CONFIG).read())[1] + "\n")


def host(*arguments, quiet=False):
    """node_profile.sh ``arguments`` in the host's namespaces: (exit code, output), the output in this Pod's log
    too unless ``quiet``."""
    result = subprocess.run(
        ["nsenter", "--target", "1", "--mount", "--uts", "--ipc", "--net", "--",
         "bash", f"{ON_HOST}/node_profile.sh", *arguments],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if not quiet:
        print(result.stdout, end="", flush=True)
    return result.returncode, result.stdout


def state(status):
    """(label value, report) from the script's status lines: kubelet-restart-required when a rule holds only after a
    restart of kubelet, drift when another fails, with those rules as the report."""
    failed = [line for line in status.splitlines() if line.startswith(("KUBELET", "DRIFT"))]
    report = "; ".join(line.split(None, 1)[1] for line in failed)
    if any(line.startswith("KUBELET") for line in failed):
        return "kubelet-restart-required", report
    return ("drift", report) if failed else ("ok", "")


def publish(value, report, labels={}, *, expected_node=None, **annotations):
    """The state on this Pod's Node, through the API server with the Pod's service account, with how long the
    host's last boot took (boot_report.py: seconds from the power button to each milestone)."""
    boot = read_json(f"{HOST}/boot_report.json")
    metadata = {"labels": dict(labels, **{STATE: value}), "annotations": {
        REPORT: report[:1000], BOOT: json.dumps(boot.get("seconds_from_power_button", {})), **annotations}}
    if expected_node is not None:  # the precondition of an operator's one-shot restart
        metadata.update(uid=expected_node["uid"], resourceVersion=expected_node["resourceVersion"])
    kube.patch_node(metadata)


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


def identify(labels, value):
    """Which robot this x86 is, for its device layer (the host's /run/rlark/s1u/robot.json, and roll-call.json), from the
    Node's ``labels``; not while the node profile's state ``value`` says the host's CPUs do not follow the profile yet."""
    if value == "kubelet-restart-required" or ROBOT not in labels or BODY not in labels:
        return
    # The roll call's commissioned gestures (the Addon's rollCall), before robot.json starts the device layer, which
    # reads them at its start; without them the robot has no roll call.
    roll_call = os.environ["S1U_ROLL_CALL"]
    if roll_call:
        kube.replace(f"{HOST}/roll-call.json", roll_call + "\n")
    elif os.path.exists(f"{HOST}/roll-call.json"):
        os.remove(f"{HOST}/roll-call.json")
    kube.replace(f"{HOST}/robot.json", json.dumps(dict(robot_identifier=labels[ROBOT], body=labels[BODY])) + "\n")


def self_check():
    """(label value, annotation) of the robot's self-check as its device layer left it on the host."""
    try:
        result = json.load(open(f"{HOST}/self-check.json"))
    except (OSError, ValueError):  # none yet (a robot that just joined, or booted), or being written
        return "pending", "{}"
    failed = [item for item in result["items"] if not item["ok"]]
    # At most 2000 characters, and JSON: what is cut is the failed items' details, each to the same length at most.
    for cut in range(2000, -1, -10):
        text = json.dumps(dict(round=result["round"], checked_at=result["checked_at"], failed=[
            dict(name=item["name"], detail=item["detail"][:cut]) for item in failed]), ensure_ascii=False)
        if len(text) <= 2000:
            return result["state"], text


def lease(**held):
    """The tuner's word to the robot's power service, on the host: the lease of a maintenance (kind, of, power: what
    the robot is lowered to, why, held: whether it has been taken, since), or that there is none."""
    kube.replace(f"{HOST}/maintenance", json.dumps(dict(dict(kind=""), **held, until=time.time() + LEASE_SECONDS)) + "\n")


def lowered(kind, sleep=time.sleep):
    """Why the robot is not down yet for a restart of ``kind`` after LOWER_PASS_SECONDS, "" once it is: the power
    service stops the driver at once when it reads the lease, and the motors once the arms have sunk."""
    until = time.monotonic() + LOWER_PASS_SECONDS
    while True:
        up = host("up", kind, quiet=True)[1].strip()
        if not up or time.monotonic() >= until:
            return up
        sleep(0.5)


def running(kind):
    """What a restart of ``kind`` changes: the boot's identifier (host), kubelet's start in clock ticks since boot
    (kubelet; this Pod is in the host's PID namespace)."""
    if kind == "host":
        return open("/proc/sys/kernel/random/boot_id").read().strip()
    for path in glob.glob("/proc/[0-9]*/comm"):
        try:
            if open(path).read().strip() == "kubelet":
                return open(os.path.dirname(path) + "/stat").read().rsplit(")", 1)[1].split()[19]
        except OSError:  # it ended meanwhile
            pass
    return None


def restart(kind, record, profile, current, now):
    """Whether the restart of ``kind`` this ``profile`` needs is tried now: (the record to keep on the Node, None)
    when it is, else (None, why not). ``record`` is the last attempt's, ``current`` what running(kind) reads now."""
    if record.get("kind") != kind or record.get("profile") != profile:
        record = dict(kind=kind, profile=profile, attempts=0)
    elif record["was"] != current:
        return None, "it was restarted for this profile and the rules still do not hold"
    elif now - record["at"] < RESTART_SECONDS:
        return None, "%s %d s ago" % (UNDER_WAY, now - record["at"])
    elif record["attempts"] >= ATTEMPTS:
        return None, "%d attempts did not restart it; the last said: %s" % (record["attempts"], record.get("said"))
    return dict(record, was=current, at=now, attempts=record["attempts"] + 1), None


def relink():
    """Whether a restart the host's station-gateway asks for holds the robot (the site is gone for minutes): lowers it,
    restarts it once it is down. Each request is tried once; one older than the host's boot was done."""
    link = read_json(LINK_FILE)
    asked = link.get("restart")
    booted = next(int(line.split()[1]) for line in open("/proc/stat") if line.startswith("btime"))
    if link.get("state") != "down" or not asked or asked["at"] < booted:
        return False
    record = f"{HOST}/link-restart.json"  # what became of the last request this boot
    tried = read_json(record)
    if tried.get("id") != asked["id"]:
        tried = {}
    of, now, held = "link restart %d" % asked["id"], time.time(), read_json(f"{HOST}/maintenance")
    mine = held.get("of") == of
    if tried.get("given_up") or held.get("held") and not mine:
        return False  # the gateway asks again later; or another maintenance holds the robot: its restart is the one
    power = open(f"{HOST}/power-state").read() if os.path.exists(f"{HOST}/power-state") else ""
    if not mine and power in ("estop", "fault"):
        print("%s waits: the robot is in %s" % (of, power), flush=True)
        return False
    since = held["since"] if mine else now
    if now - tried.get("restarted_at", since) > LOWER_SECONDS:
        print("%s: not restarted within %d s; the lease is given up" % (of, LOWER_SECONDS), flush=True)
        kube.replace(record, json.dumps(dict(id=asked["id"], given_up=True)))
        lease()
        return False
    lease(kind="host", of=of, power=CEILING["host"], why="restarting the robot: %s" % asked["why"], since=since, held=True)
    if tried:
        return True  # asked of the vendor already: a second one would cut into its restart of the Orin and the x86
    up = lowered("host")
    if up:
        print("%s: lowering the robot: %s" % (of, up), flush=True)
        return True
    if host("reboot")[0] == 0:
        kube.replace(record, json.dumps(dict(id=asked["id"], restarted_at=now)))
    return True


def follow(profile, source):
    """One pass against the API server: the state on the Node, and one step of the maintenance the robot needs."""
    value, report = state(host("status")[1])
    reading = READER.submit(host, "facts", quiet=True)  # while the robot comes down, not after it
    metadata = kube.node_metadata()
    labels, annotations = metadata.get("labels", {}), metadata.get("annotations", {})
    identify(labels, value)
    records = {key: json.loads(annotations.get(key, "{}")) for key in (RESTART, REQUESTED, OPERATOR_RESTART_STATE)}
    seen = Seen(value, report, metadata, records, *restart_request(labels, metadata, records), profile, source, time.time())
    work, notes, expired = needed_restart(seen)
    work = work or own_maintenance(seen)
    step = advance(work, seen)
    report = notes + report
    if work:
        detail = " (%s)" % step.why if step.why and step.why != work.why else ""
        report = "%s: %s%s; %s" % (work.why, step.where, detail, report)
    conforms, told = node_report(seen, work, step, expired, node_spec.parse(reading.result()[1]))
    attempt, expected = step.attempt, None
    if attempt and work.record == OPERATOR_RESTART_STATE:
        expected = operator_claim(work, metadata["uid"])
        attempt = attempt if expected else None
    if not attempt:
        publish(value, report, conforms, **told)
        return
    # The attempt is on the Node before it is made: a restart of the host ends this Pod.
    publish(value, report, conforms, expected_node=expected, **dict(told, **{work.record: json.dumps(attempt)}))
    said = host("reboot" if work.kind == "host" else "restart-kubelet")[1]
    if work.record != OPERATOR_RESTART_STATE:
        publish(value, report, conforms, **dict(told, **{work.record: json.dumps(dict(attempt, said=said[-300:]))}))


def operator_claim(work, uid):
    """The Node read anew where the operator's request still stands on it, whose resourceVersion the attempt's record is
    then written against, or None: an operator's restart is one-shot."""
    live = kube.node_metadata()
    if (live.get("uid") != uid or operator_restart(live, time.time()) != work.key
            or live.get("labels", {}).get(POWER_STATE) in ("estop", "fault")):
        return None
    return live


def maintenance_report(seen, work, step):
    if not work:
        return {}
    before = json.loads(seen.annotations.get(MAINTENANCE, "{}"))
    same = (before.get("of"), before.get("state")) == (work.of, step.where)
    report = dict(kind=work.kind, of=work.of, state=step.where, why=step.why, change=os.environ["S1U_IMAGE"],
                  since=before["since"] if same else seen.now)
    return dict(report, retry=step.retry) if step.retry else report


def rollout_report(seen, step):
    """Where the robot is with the image it runs."""
    change, before = os.environ["S1U_IMAGE"], json.loads(seen.annotations.get(ROLLOUT, "{}"))
    if seen.value == "ok" and seen.labels.get(node_spec.ORIN) in ("ok", "time_chain_down") and step.where == "none":
        stage, why = "done", ""
    elif step.where == "failed":
        stage, why = "failed", step.why
    else:
        stage, why = "paused" if paused() else "acting", paused()
    same = (before.get("change"), before.get("state")) == (change, stage)
    return dict(change=change, state=stage, why=why, since=before["since"] if same else seen.now)


def node_report(seen, work, step, expired_operator, facts):
    """(labels, annotations) to publish on this Node for conformance, rollout, maintenance, self-check and operator state."""
    rollout = rollout_report(seen, step)
    failing, marks = node_spec.conformance(facts, seen.labels, seen.annotations, seen.value, seen.source)
    checked, self_checked = self_check()
    record = facts["record"]
    annotations = dict(marks, **{
        SERIAL: record["body serial"], PARAMETERS: record["body parameters"],
        node_spec.SPEC: seen.profile, node_spec.FACTS: json.dumps(facts, sort_keys=True),
        node_spec.REPORT: "; ".join(failing)[:2000], SSH_KEYS_ANNOTATION: host("ssh-keys", quiet=True)[1].strip(),
        ROLLOUT: json.dumps(rollout), MAINTENANCE: json.dumps(maintenance_report(seen, work, step)),
        IMAGES: json.dumps(dict(robot=os.environ["S1U_IMAGE"], device=os.environ["S1U_DEVICE_IMAGE"])),
        SELF_CHECK: self_checked})
    # The installer's declaration, from its own record on the host ("<package>.<digest>"), where the Node lacks it.
    installed = record["installed from"]
    if INSTALL_SPEC not in seen.annotations and not installed.startswith(".") and not installed.endswith("."):
        annotations.update({INSTALL_SPEC: installed, INSTALL_STATE: "ok"})
    if seen.records[seen.request_record]:
        annotations[seen.request_record] = json.dumps(seen.records[seen.request_record])
    labels = {node_spec.CONFORMANCE: "not-ok" if failing else "ok", ROLLOUT_STATE: rollout["state"],
              SELF_CHECK_STATE: checked, MAINTENANCE_STATE: step.where}
    if not seen.metadata.get("deletionTimestamp"):
        labels.update(operator_labels(seen, expired_operator))
    return labels, annotations


def operator_labels(seen, expired):
    """What the station operator reads: the Node instance it may ask of, its request that is done, one that expired."""
    labels = {OPERATOR_RESTART: seen.metadata["uid"]}
    request, record = operator_restart(seen.metadata), seen.records[OPERATOR_RESTART_STATE]
    if request and record.get("profile") == request and "done" in record:
        labels[OPERATOR_COMPLETED] = request
    if expired:
        labels[OPERATOR_EXPIRED] = expired
    return labels


def paused():
    return "the Addon's parameter rollout is paused" if os.environ["S1U_NODE_ROLLOUT"] == "paused" else ""


def needed_restart(seen):
    """(work, notes, expired) of the restart the robot needs now: kubelet's for its profile, else the one a person asks
    for, only of a node whose profile holds. ``notes`` says what became of a request that gives no work, ``expired`` is
    an operator's that ran out. A request seen done, or refused, is recorded so in ``seen.records``."""
    kubelet_only = seen.value == "kubelet-restart-required"
    if kubelet_only and os.environ["S1U_NODE_REBOOT"] == "idle":
        return Work("kubelet", "kubelet %s" % seen.profile, "restarting kubelet for its node profile", RESTART, seen.profile), "", ""
    request, asked = seen.request, seen.records[seen.request_record]
    if not request:
        return None, "", ""
    tried = asked.get("profile") == request
    if tried and "was" in asked and asked["was"] != running(asked["kind"]):
        if "done" not in asked:
            done = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(seen.now))
            seen.records[seen.request_record] = dict(asked, done=done)
        return None, "", ""
    if tried and "failed" in asked:
        return None, "", ""  # over: people were told so, and a restart later on would surprise them
    by_operator = seen.request_record == OPERATOR_RESTART_STATE
    if by_operator and not operator_restart(seen.metadata, seen.now):
        return None, f"operator restart {request} expired; ", "" if tried else request
    if by_operator and tried:
        return None, f"operator restart {request} is awaiting a boot observation; ", ""
    if seen.value != "ok" and not kubelet_only:
        if not by_operator and not tried:
            seen.records[REQUESTED] = dict(
                profile=request, failed="refused, the node profile does not hold: " + seen.report[:300])
        return None, f"restart request {request} refused, the node profile does not hold; ", ""
    # A profile that wants only kubelet restarted gets only that: a whole restart would lower the robot for nothing.
    kind, what = ("kubelet", "kubelet") if kubelet_only else ("host", "the robot")
    return Work(kind, "request %s" % request, "restarting %s on request %s" % (what, request), seen.request_record, request), "", ""


def own_maintenance(seen):
    """The Orin's switch or the clock's jump, where one is due, or None. A request that is done, waits or is refused
    holds neither back."""
    orin = json.loads(seen.annotations.get(ORIN_ALL, "{}"))
    switching = sorted("%s %s" % (payload, versions["wanted"]) for payload, versions in orin.get("payloads", {}).items()
                       if versions.get("running") not in (None, versions["wanted"]))
    if orin.get("power_mode", "0000") != "0000":
        switching.append("the MAXN power mode")
    if orin.get("camera_timestamps") == "vendor":
        switching.append("the camera timestamps")
    if switching:
        return Work("payload", "Orin %s" % ", ".join(switching), "switching the Orin to %s" % ", ".join(switching))
    clocked = read_json(f"{HOST}/clock.json") if seen.source else {}
    if not clocked or seen.now - clocked["at"] >= 60:
        return None
    # Whatever S1U_NODE_REBOOT says: the jump only stops the driver for seconds, while a robot kept ready would
    # slew a large offset at 500 ppm for days.
    if clocked.get("surplus"):
        return Work("clock", "clock", "ending %d surplus copies of the vendor's time chain" % clocked["surplus"])
    # Past half the round trip: an exchange queued on a busy link proves no offset (contested has none).
    if abs(clocked.get("offset_ms", 0.0)) - clocked.get("round_trip_ms", 0.0) / 2 > STEP_SECONDS * 1e3:
        return Work("clock", "clock", "jumping the clock %+.0f ms to the site's time" % -clocked["offset_ms"])
    return None


def waiting_reason(work, seen):
    """Why ``work`` may not begin yet, or '': paused (a person's request and the clock are not), estop/fault, or
    motors on under attended powerOff. A Run using the robot is no reason: the power service takes it under the lease."""
    power = seen.labels.get(POWER_STATE)
    if not work.of.startswith("request") and work.kind != "clock" and paused():
        return paused()
    if power in ("estop", "fault"):
        return "the robot is in %s" % power
    attended = os.environ["S1U_NODE_POWER_OFF"] == "attended"
    if work.record == OPERATOR_RESTART_STATE and power in ("powered", "ready") and attended:
        return ("its motors are on and powering them off is a person's (the Addon's parameter powerOff): power the "
                "robot off on its node page")
    return ""


def advance(work, seen):
    """Where the robot is with ``work``: its lease taken, renewed or given up, and the Orin's container told whether it
    may switch a payload."""
    step = take_or_renew(work, seen) if work else Step()
    if step.where == "failed" and work.record == REQUESTED:  # a person asks again; it is not begun again by itself
        asked = seen.records[REQUESTED]
        seen.records[REQUESTED] = dict(asked if asked.get("profile") == work.key else {}, profile=work.key, failed=step.why)
        step = step._replace(retry=None)
    is_up = seen.labels.get(POWER_STATE) in ("powered", "ready")
    if step.where == "waiting" and work.kind == "host" and not is_up:
        # A restart of the robot is due and the robot is not up: it is not brought up meanwhile, only to be lowered
        # again for the restart. The lease is asked for and not held: nothing is lowered, nothing raised.
        lease(kind=work.kind, of=work.of, power=CEILING[work.kind], why="%s: %s" % (work.why, step.why), since=seen.now, held=False)
    elif step.where in ("none", "waiting", "failed"):
        lease()  # no maintenance holds the robot: its power service keeps it at its desired state
    told = "waiting: the node tuner's maintenance\n"  # to the Orin's container: may it switch a payload's version
    if work and work.kind == "payload":
        told = "allowed\n" if step.where == "acting" else "waiting: %s\n" % step.why
    kube.replace(f"{HOST}/rollout", told)
    return step


def take_or_renew(work, seen):
    """One step of ``work``: failed already, waiting to begin, or under its lease, taken here if it is not held yet."""
    attempt = None
    if work.record:
        # Whether this restart is still to be tried: one that happened and did not help, or did not happen three
        # times, is not, and the robot is not lowered for it.
        attempt, said = restart(work.kind, seen.records[work.record], work.key, running(work.kind), seen.now)
        if not attempt and not said.startswith(UNDER_WAY):
            return Step("failed", said)
    before = json.loads(seen.annotations.get(MAINTENANCE, "{}"))
    if before.get("of") == work.of and before.get("state") == "failed" and seen.now < before.get("retry", 0):
        return Step("failed", before["why"], retry=before["retry"])
    held = read_json(f"{HOST}/maintenance")
    if held.get("of") != work.of or not held.get("held"):
        why = waiting_reason(work, seen)
        if why:
            return Step("waiting", why)
        held = dict(kind=work.kind, of=work.of, power=CEILING[work.kind], why=work.why, since=seen.now)
    step = under_lease(work, held, seen.now)
    # The restart is asked for under a held lease, of a robot that is down.
    return step._replace(attempt=attempt) if step.where == "acting" else step


def under_lease(work, held, now):
    """The lease ``held`` for ``work`` taken or renewed, and how far the robot is under it."""
    lease(**{key: held[key] for key in ("kind", "of", "power", "why", "since")}, held=True)
    elapsed = now - held["since"]
    if work.kind == "payload":
        if elapsed > PAYLOAD_SECONDS:
            return Step("failed", "the Orin did not switch within %d s" % PAYLOAD_SECONDS, retry=now + FAILED_SECONDS)
        return Step("acting", work.why)
    up = lowered(work.kind)
    if up and elapsed > LOWER_SECONDS:
        return Step("failed", "the robot did not come down within %d s: %s" % (LOWER_SECONDS, up), retry=now + FAILED_SECONDS)
    if up:
        return Step("lowering", up)
    if work.kind == "clock" and elapsed > CLOCK_SECONDS:
        return Step("failed", "%s: not within %d s of the driver's stop" % (work.why, CLOCK_SECONDS), retry=now + FAILED_SECONDS)
    return Step("acting", work.why)


def watch(requested):
    """Sets ``requested`` the moment a restart is asked for on this Node (the label REQUEST; a watch of this one Node,
    started anew every 30 s). The request the Node has when this begins is the first pass's."""
    seen, first = None, True
    for _, metadata in kube.watch_node("the Node is not watched, a restart asked for is seen within a minute"):
        value = (metadata.get("labels", {}).get(REQUEST), operator_restart(metadata))
        if any(value) and value != seen and not first:
            requested.set()
        seen, first = value, False


def rest():
    """Nothing more to do in this container, which kubelet would start again if it ended."""
    while True:
        time.sleep(3600)


def uninstall():
    if os.path.exists(RESTART_OWNER):
        os.remove(RESTART_OWNER)  # relink no longer runs here
    code, said = host("uninstall")
    if code:
        publish("drift", said[-900:])
        raise SystemExit(code)
    publish("removed", "the host is as before the node profile from its next boot")


def install():
    code, said = host("install", f"{ON_HOST}/node_profile.env")
    if code:
        publish("drift", "install failed: " + said[-900:])
        raise SystemExit(code)
    with open(RESTART_OWNER, "w") as owner:
        owner.write("s1u-robot\n")


def keep_host():
    """What needs no API server: a robot cut off from the site still follows its profile."""
    kube.replace(f"{HOST}/operator_keys", open(SSH_KEYS).read() if os.path.exists(SSH_KEYS) else "")
    host("apply")


def node_category():
    """This Node's category, waited for while the API server is away. A host this tuner installed before the outage (its
    RESTART_OWNER is there) is a robot: it follows its profile meanwhile and is restarted when its gateway asks."""
    while True:
        try:
            return kube.node_metadata().get("labels", {}).get(CATEGORY)
        except AWAY as error:
            print("the Node is not reached, again in a minute: %s" % error, flush=True)
        installed = os.environ["S1U_NODE_WANTED"] != "removed" and os.path.exists(RESTART_OWNER)
        if installed:
            keep_host()
        time.sleep(10 if installed and relink() else 60)


def main():
    keep_api_server()
    for name in HOST_FILES:
        shutil.copy(f"{SOURCE}/{name}", f"{HOST}/{name}")
    category = node_category()
    if category != "robot":
        # The profile rewrites a host's CPU affinities and kubelet: only a robot's (the robot cluster's control plane
        # is a workstation, and a selector by cluster would reach it).
        print("this node is not a robot (%s): nothing is installed" % category, flush=True)
        rest()
    if os.environ["S1U_NODE_WANTED"] == "removed":
        uninstall()
        rest()
    install()
    profile = hashlib.sha256(b"".join(open(f"{SOURCE}/{name}", "rb").read() for name in (
        *HOST_FILES, "node_spec.py"))).hexdigest()[:16]
    # The Addon's timeSource: declared, the clock must be locked to it. An empty one comes as no variable at all.
    source = os.environ.get("S1U_SITE_TIME_SOURCE", "")
    # Off the SDK core and the device layer's CPUs, which kubelet's pool for Pods holds too: what this container runs
    # on the host every minute stays with it.
    os.sched_setaffinity(0, kube.cpus(kube.profile(f"{SOURCE}/node_profile.env")["S1U_KUBERNETES_CPUS"]))
    requested = threading.Event()
    threading.Thread(target=watch, args=(requested,), daemon=True).start()
    while True:
        keep_api_server()
        if not requested.is_set():  # a restart asked for does not wait for what the next pass does as well
            keep_host()
        requested.clear()
        relinking = False
        try:
            # The restart a cut-off robot needs first: with it held, nothing of the API server's is done meanwhile.
            relinking = relink()
            if not relinking:
                follow(profile, source)
        except AWAY as error:
            print("the Node is not reached, again in a minute: %s" % error, flush=True)
        if "--once" in sys.argv:
            return
        requested.wait(10 if relinking else 60)


if __name__ == "__main__":
    main()
