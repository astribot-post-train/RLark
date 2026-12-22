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
from types import SimpleNamespace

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
# A maintenance (the module's words): where the robot is with it on its Node, and what each kind lowers the robot to
# while its lease is held (the power service's desired states).
MAINTENANCE, MAINTENANCE_STATE = "rlark.io/maintenance", "rlark.io/maintenance-state"
CEILING = {"host": "off", "kubelet": "powered", "payload": "ready", "clock": "powered"}
STEP_SECONDS = 0.1  # clock/clock.py's: a clock this far off the site's is jumped, its driver stopped
CLOCK_SECONDS = 120  # the clock is jumped within this long of the driver's stop (it measures every 16 s)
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
RESTART_OWNER = os.path.join(os.path.dirname(LINK_FILE), "restart-owner")  # read by the gateway: who carries out its restart


def replace(path, text):
    """``path`` holds ``text`` from now on, written whole (readers never see half of it) and only when it differs."""
    if not os.path.exists(path) or open(path).read() != text:
        with open(path + ".new", "w") as told:
            told.write(text)
        os.replace(path + ".new", path)


def keep_api_server():
    """The API server of this robot's kubelet, for every container of the robot that mounts /host (kube.api_server)."""
    replace(f"{HOST}/api-server", re.search(r"server:\s*https://(\S+)", open(KUBELET_CONFIG).read())[1] + "\n")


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
    boot = json.load(open(f"{HOST}/boot_report.json")) if os.path.exists(f"{HOST}/boot_report.json") else {}
    metadata = {"labels": dict(labels, **{STATE: value}), "annotations": {
        REPORT: report[:1000], BOOT: json.dumps(boot.get("seconds_from_power_button", {})), **annotations}}
    if expected_node is not None:  # the precondition of an operator's one-shot restart
        metadata.update(uid=expected_node["uid"], resourceVersion=expected_node["resourceVersion"])
    kube.patch_node(metadata)


def operator_restart(metadata, live_at=None):
    """The operator's restart request issued for this Node instance (and unexpired at ``live_at`` if given), or ''."""
    if not metadata.get("uid") or metadata.get("deletionTimestamp"):
        return ""
    labels = metadata.get("labels", {})
    request = labels.get(OPERATOR_REQUEST, "")
    if (labels.get(OPERATOR_REQUEST + "-uid") != metadata["uid"] or labels.get("rlark.io/robot-model") != "s1u"
            or labels.get("rlark.io/robot-holder") == "vendor"):
        return ""
    prefix, _, suffix = request.partition("-")
    if prefix != "operator" or len(suffix) != 20 or any(digit not in "0123456789abcdef" for digit in suffix):
        return ""
    if live_at is not None:
        deadline = labels.get(OPERATOR_REQUEST + "-expires", "")
        if not (deadline.isdecimal() and len(deadline) <= 11 and live_at < int(deadline) <= live_at + 125):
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
        replace(f"{HOST}/roll-call.json", roll_call + "\n")
    elif os.path.exists(f"{HOST}/roll-call.json"):
        os.remove(f"{HOST}/roll-call.json")
    replace(f"{HOST}/robot.json", json.dumps(dict(robot_identifier=labels[ROBOT], body=labels[BODY])) + "\n")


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
    with open(f"{HOST}/maintenance.new", "w") as told:
        told.write(json.dumps(dict(dict(kind=""), **held, until=time.time() + LEASE_SECONDS)) + "\n")
    os.replace(f"{HOST}/maintenance.new", f"{HOST}/maintenance")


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
        return None, "its restart was asked for %d s ago" % (now - record["at"])
    elif record["attempts"] >= ATTEMPTS:
        return None, "%d attempts did not restart it; the last said: %s" % (record["attempts"], record.get("said"))
    return dict(record, was=current, at=now, attempts=record["attempts"] + 1), None


def relink():
    """Whether a restart the host's station-gateway asks for holds the robot (relink above): lowers it, restarts it once
    it is down. Each request is tried once; one older than the host's boot was done."""
    link = json.load(open(LINK_FILE)) if os.path.exists(LINK_FILE) else {}
    asked = link.get("restart")
    booted = next(int(line.split()[1]) for line in open("/proc/stat") if line.startswith("btime"))
    if link.get("state") != "down" or not asked or asked["at"] < booted:
        return False
    held = json.load(open(f"{HOST}/maintenance")) if os.path.exists(f"{HOST}/maintenance") else {}
    of, now = "link restart %d" % asked["id"], time.time()
    record = f"{HOST}/link-restart.json"  # what became of the last request this boot
    tried = json.load(open(record)) if os.path.exists(record) else {}
    tried = tried if tried.get("id") == asked["id"] else {}
    if tried.get("given_up") or held.get("held") and held["of"] != of:
        return False  # the gateway asks again later; or another maintenance holds the robot: its restart is the one
    power = open(f"{HOST}/power-state").read() if os.path.exists(f"{HOST}/power-state") else ""
    if held.get("of") != of and power in ("estop", "fault"):
        print("%s waits: the robot is in %s" % (of, power), flush=True)
        return False
    since = held["since"] if held.get("of") == of else now
    if now - tried.get("restarted_at", since) > LOWER_SECONDS:
        print("%s: not restarted within %d s; the lease is given up" % (of, LOWER_SECONDS), flush=True)
        replace(record, json.dumps(dict(id=asked["id"], given_up=True)))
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
        replace(record, json.dumps(dict(id=asked["id"], restarted_at=now)))
    return True


def follow(profile, source):
    """One pass against the API server: the state on the Node, and one step of the maintenance the robot needs."""
    value, report = state(host("status")[1])
    reading = READER.submit(host, "facts", quiet=True)  # while the robot comes down, not after it
    metadata = kube.node_metadata()
    labels, annotations = metadata.get("labels", {}), metadata.get("annotations", {})
    identify(labels, value)
    records = {key: json.loads(annotations.get(key, "{}")) for key in (RESTART, REQUESTED, OPERATOR_RESTART_STATE)}
    request, request_record = restart_request(labels, metadata, records)
    ctx = SimpleNamespace(
        value=value, report=report, labels=labels, annotations=annotations, metadata=metadata, records=records,
        request=request, request_record=request_record, profile=profile, source=source, now=time.time(),
        change=os.environ["S1U_IMAGE"], before=json.loads(annotations.get(MAINTENANCE, "{}")),
        paused="the Addon's parameter rollout is paused" if os.environ["S1U_NODE_ROLLOUT"] == "paused" else "",
    )
    choice = choose_work(ctx)
    work = choice["work"]
    step = advance(work, ctx)
    report = choice["notes"] + report
    if work:
        report = "%s: %s%s; %s" % (work["why"], step["where"], " (%s)" % step["why"] if step["why"] and step["why"] != work["why"] else "", report)
    conforms, identity = node_report(ctx, work, step, choice["expired"], node_spec.parse(reading.result()[1]))
    attempt = step["attempt"]
    operator_attempt = bool(attempt and work.get("record") == OPERATOR_RESTART_STATE)
    expected = None
    if operator_attempt:
        expected = kube.node_metadata()
        if (expected.get("uid") != metadata["uid"] or operator_restart(expected, time.time()) != work["key"]
                or expected.get("labels", {}).get(POWER_STATE) in ("estop", "fault")):
            attempt, expected = None, None
    # The attempt is on the Node before it is made: a restart of the host ends this Pod.
    # An operator's restart is one-shot: its precondition is the re-read Node's uid and resourceVersion.
    precondition = {"expected_node": expected} if expected is not None else {}
    publish(value, report, conforms, **dict(identity, **({work["record"]: json.dumps(attempt)} if attempt else {})), **precondition)
    if attempt:
        said = host("reboot" if work["kind"] == "host" else "restart-kubelet")[1]
        if not operator_attempt:
            publish(value, report, conforms, **dict(identity, **{work["record"]: json.dumps(dict(attempt, said=said[-300:]))}))


def node_report(ctx, work, step, expired_operator, facts):
    """(labels, annotations) to publish on this Node for conformance, rollout, maintenance, self-check and operator state."""
    where, why, retry = step["where"], step["why"], step["retry"]
    maintenance = dict(kind=work["kind"], of=work["of"], state=where, why=why, change=ctx.change, since=(
        ctx.before["since"] if (ctx.before.get("of"), ctx.before.get("state")) == (work["of"], where) else ctx.now),
        **(dict(retry=retry) if retry else {})) if work else {}
    rolled = json.loads(ctx.annotations.get(ROLLOUT, "{}"))
    stage = ("done" if ctx.value == "ok" and ctx.labels.get(node_spec.ORIN) in ("ok", "time_chain_down") and where == "none" else
             "failed" if where == "failed" else "paused" if ctx.paused else "acting")
    rollout = dict(change=ctx.change, state=stage, why="" if stage == "done" else why if stage == "failed" else ctx.paused, since=(
        rolled["since"] if (rolled.get("change"), rolled.get("state")) == (ctx.change, stage) else ctx.now))
    failing, marks = node_spec.conformance(facts, ctx.labels, ctx.annotations, ctx.value, ctx.source)
    identity = dict(marks, **{
        SERIAL: facts["record"]["body serial"], PARAMETERS: facts["record"]["body parameters"],
        # The installer's declaration, from its own record on the host, where the Node lacks it.
        **({INSTALL_SPEC: facts["record"]["installed from"], INSTALL_STATE: "ok"}
           if INSTALL_SPEC not in ctx.annotations and not facts["record"]["installed from"].startswith(".")
           and not facts["record"]["installed from"].endswith(".") else {}),
        node_spec.SPEC: ctx.profile, node_spec.FACTS: json.dumps(facts, sort_keys=True),
        node_spec.REPORT: "; ".join(failing)[:2000], SSH_KEYS_ANNOTATION: host("ssh-keys", quiet=True)[1].strip(),
        ROLLOUT: json.dumps(rollout), MAINTENANCE: json.dumps(maintenance),
        IMAGES: json.dumps(dict(robot=ctx.change, device=os.environ["S1U_DEVICE_IMAGE"]))})
    checked, identity[SELF_CHECK] = self_check()
    conforms = {node_spec.CONFORMANCE: "not-ok" if failing else "ok", ROLLOUT_STATE: stage, SELF_CHECK_STATE: checked,
                MAINTENANCE_STATE: where}
    operator = operator_restart(ctx.metadata)
    if ctx.metadata.get("uid") and not ctx.metadata.get("deletionTimestamp"):
        conforms[OPERATOR_RESTART] = ctx.metadata["uid"]
        if operator and ctx.records[OPERATOR_RESTART_STATE].get("profile") == operator and "done" in ctx.records[OPERATOR_RESTART_STATE]:
            conforms[OPERATOR_COMPLETED] = operator
        if expired_operator:
            conforms[OPERATOR_EXPIRED] = expired_operator
    if ctx.records[ctx.request_record]:
        identity[ctx.request_record] = json.dumps(ctx.records[ctx.request_record])
    return conforms, identity


def choose_work(ctx):
    """The one maintenance the robot needs now (dict of work, notes, expired): the kubelet restart its profile needs,
    the restart a person asks for (only of a node whose profile holds), the Orin's payload switch, the clock's jump.
    A request seen done, or refused, is recorded so in ``ctx.records``."""
    asked, is_operator = ctx.records[ctx.request_record], ctx.request_record == OPERATOR_RESTART_STATE
    needed = ctx.value == "kubelet-restart-required"
    work, notes, expired = None, "", ""
    if needed and os.environ["S1U_NODE_REBOOT"] == "idle":
        work = dict(kind="kubelet", of="kubelet %s" % ctx.profile, why="restarting kubelet for its node profile",
                    record=RESTART, key=ctx.profile)
    elif ctx.request and asked.get("profile") == ctx.request and "was" in asked and asked["was"] != running(asked["kind"]):
        if "done" not in asked:
            ctx.records[ctx.request_record] = dict(asked, done=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(ctx.now)))
    elif ctx.request and asked.get("profile") == ctx.request and "failed" in asked:
        pass  # over: people were told so, and a restart later on would surprise them
    elif is_operator and not operator_restart(ctx.metadata, ctx.now):
        expired = ctx.request if asked.get("profile") != ctx.request else ""
        notes = f"operator restart {ctx.request} expired; "
    elif is_operator and asked.get("profile") == ctx.request:
        notes = f"operator restart {ctx.request} is awaiting a boot observation; "
    elif ctx.request and ctx.value not in ("ok", "kubelet-restart-required"):
        notes = f"restart request {ctx.request} refused, the node profile does not hold; "
        if not is_operator and asked.get("profile") != ctx.request:
            ctx.records[REQUESTED] = dict(profile=ctx.request, failed="refused, the node profile does not hold: " + ctx.report[:300])
    elif ctx.request:
        # A profile that wants only kubelet restarted gets only that: a whole restart would lower the robot for nothing.
        work = dict(kind="kubelet" if needed else "host", of="request %s" % ctx.request, why="restarting %s on request %s" % (
            "kubelet" if needed else "the robot", ctx.request), record=ctx.request_record, key=ctx.request)
    if work:
        return dict(work=work, notes=notes, expired=expired)
    # A request that is done, waits or is refused holds nothing back: the Orin's switch and the clock's jump go on.
    orin = json.loads(ctx.annotations.get(ORIN_ALL, "{}"))
    switching = sorted("%s %s" % (payload, versions["wanted"]) for payload, versions in orin.get("payloads", {}).items()
                       if versions.get("running") not in (None, versions["wanted"]))
    switching += ["the MAXN power mode"] if orin.get("power_mode", "0000") != "0000" else []
    switching += ["the camera timestamps"] if orin.get("camera_timestamps") == "vendor" else []
    clocked = json.load(open(f"{HOST}/clock.json")) if ctx.source and os.path.exists(f"{HOST}/clock.json") else {}
    fresh = clocked and ctx.now - clocked["at"] < 60
    if switching:
        work = dict(kind="payload", of="Orin %s" % ", ".join(switching), why="switching the Orin to %s" % ", ".join(switching))
    elif fresh and clocked.get("surplus"):
        # Whatever S1U_NODE_REBOOT says: the jump only stops the driver for seconds, while a robot kept ready would
        # slew a large offset at 500 ppm for days.
        work = dict(kind="clock", of="clock", why="ending %d surplus copies of the vendor's time chain" % clocked["surplus"])
    # Past half the round trip: an exchange queued on a busy link proves no offset (contested has none).
    elif fresh and abs(clocked.get("offset_ms", 0.0)) - clocked.get("round_trip_ms", 0.0) / 2 > STEP_SECONDS * 1e3:
        work = dict(kind="clock", of="clock", why="jumping the clock %+.0f ms to the site's time" % -clocked["offset_ms"])
    return dict(work=work, notes=notes, expired=expired)


def waiting_reason(work, ctx):
    """Why ``work`` may not begin yet, or '': paused (a person's request and the clock are not), estop/fault, or
    motors on under attended powerOff. A Run using the robot is no reason: the power service takes it under the lease."""
    if not work["of"].startswith("request") and work["kind"] != "clock" and ctx.paused:
        return ctx.paused
    if ctx.labels.get(POWER_STATE) in ("estop", "fault"):
        return "the robot is in %s" % ctx.labels[POWER_STATE]
    if (work.get("record") == OPERATOR_RESTART_STATE and ctx.labels.get(POWER_STATE) in ("powered", "ready")
            and os.environ["S1U_NODE_POWER_OFF"] == "attended"):
        return ("its motors are on and powering them off is a person's (the Addon's parameter powerOff): power the "
                "robot off on its node page")
    return ""


def active_lease(work, held, now):
    """Renew an active maintenance lease and return (where, why, retry) for its current progress or timeout."""
    lease(**{key: held[key] for key in ("kind", "of", "power", "why", "since")}, held=True)
    elapsed = now - held["since"]
    if work["kind"] == "payload":
        if elapsed > PAYLOAD_SECONDS:
            return "failed", "the Orin did not switch within %d s" % PAYLOAD_SECONDS, now + FAILED_SECONDS
        return "acting", work["why"], None
    up = lowered(work["kind"])
    if up and elapsed > LOWER_SECONDS:
        return "failed", "the robot did not come down within %d s: %s" % (LOWER_SECONDS, up), now + FAILED_SECONDS
    if up:
        return "lowering", up, None
    if work["kind"] == "clock" and elapsed > CLOCK_SECONDS:
        return "failed", "%s: not within %d s of the driver's stop" % (work["why"], CLOCK_SECONDS), now + FAILED_SECONDS
    return "acting", work["why"], None


def advance(work, ctx):
    """Where the robot is with ``work`` (dict of where, why, attempt, retry): its lease taken, renewed or given up,
    and the Orin's container told whether it may switch a payload."""
    held = json.load(open(f"{HOST}/maintenance")) if os.path.exists(f"{HOST}/maintenance") else {}
    where, why, attempt, retry = "none", "", None, None
    if work:
        mine = ctx.before if ctx.before.get("of") == work["of"] else {}
        holds = held.get("of") == work["of"] and held.get("held")
        if "record" in work:
            # Whether this restart is still to be tried: one that happened and did not help, or did not happen three
            # times, is not, and the robot is not lowered for it.
            attempt, said = restart(work["kind"], ctx.records[work["record"]], work["key"], running(work["kind"]), ctx.now)
            if not attempt and not said.startswith("its restart was asked"):
                where, why = "failed", said
        if where != "failed" and mine.get("state") == "failed" and ctx.now < mine.get("retry", 0):
            where, why, retry = "failed", mine["why"], mine["retry"]
        if where != "failed" and not holds:
            why = waiting_reason(work, ctx)
            where = "waiting"
            if not why:
                held = dict(kind=work["kind"], of=work["of"], power=CEILING[work["kind"]], why=work["why"], since=ctx.now, held=True)
                lease(**held)
                holds = True
        if holds and where != "failed":
            where, why, retry = active_lease(work, held, ctx.now)
        if where == "failed" and work.get("record") == REQUESTED:  # a person asks again; it is not begun again by itself
            asked, retry = ctx.records[REQUESTED], None
            ctx.records[REQUESTED] = dict(asked if asked.get("profile") == work["key"] else {}, profile=work["key"], failed=why)
        if where != "acting":
            attempt = None  # the restart is asked for under a held lease, of a robot that is down
    if work and work["kind"] == "host" and where == "waiting" and ctx.labels.get(POWER_STATE) not in ("powered", "ready"):
        # A restart of the robot is due and the robot is not up: it is not brought up meanwhile, only to be lowered
        # again for the restart. The lease is asked for and not held: nothing is lowered, nothing raised.
        lease(kind=work["kind"], of=work["of"], power=CEILING[work["kind"]], why="%s: %s" % (work["why"], why), since=ctx.now, held=False)
    elif where in ("none", "waiting", "failed"):
        lease()  # no maintenance holds the robot: its power service keeps it at its desired state
    with open(f"{HOST}/rollout", "w") as told:  # for the Orin's container: its switch of a payload's version
        told.write("allowed\n" if where == "acting" and work["kind"] == "payload" else "waiting: %s\n" % (
            why if work and work["kind"] == "payload" else "the node tuner's maintenance"))
    return dict(where=where, why=why, attempt=attempt, retry=retry)


def watch(requested):
    """Sets ``requested`` the moment a restart is asked for on this Node (the label REQUEST; a watch of this one Node,
    started anew every 30 s). The request the Node has when this begins is the first pass's."""
    seen, first = None, True
    for _, metadata in kube.watch_node("the Node is not watched, a restart asked for is seen within a minute"):
        value = (metadata.get("labels", {}).get(REQUEST), operator_restart(metadata))
        if any(value) and value != seen and not first:
            requested.set()
        seen, first = value, False


def main():
    keep_api_server()
    for name in HOST_FILES:
        shutil.copy(f"{SOURCE}/{name}", f"{HOST}/{name}")
    category = kube.node_metadata().get("labels", {}).get(CATEGORY)
    if category != "robot":
        # The profile rewrites a host's CPU affinities and kubelet: only a robot's (the robot cluster's control plane
        # is a workstation, and a selector by cluster would reach it).
        print("this node is not a robot (%s): nothing is installed" % category, flush=True)
        while True:
            time.sleep(3600)
    if os.environ["S1U_NODE_WANTED"] == "removed":
        if os.path.exists(RESTART_OWNER):
            os.remove(RESTART_OWNER)  # relink no longer runs here
        code, removal = host("uninstall")
        publish("drift" if code else "removed", removal[-900:] if code else
                "the host is as before the node profile from its next boot")
        if code:
            raise SystemExit(code)
        while True:
            time.sleep(3600)
    code, install = host("install", f"{ON_HOST}/node_profile.env")
    if code:
        publish("drift", "install failed: " + install[-900:])
        raise SystemExit(code)
    with open(RESTART_OWNER, "w") as owner:
        owner.write("s1u-robot\n")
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
            with open(f"{HOST}/operator_keys", "w") as keys:
                keys.write(open(SSH_KEYS).read() if os.path.exists(SSH_KEYS) else "")
            host("apply")  # what needs no API server: a robot cut off from the site still follows its profile
        requested.clear()
        relinking = False
        try:
            # The restart a cut-off robot needs first: with it held, nothing of the API server's is done meanwhile.
            relinking = relink()
            if not relinking:
                follow(profile, source)
        except OSError as error:  # the API server is away
            print("the Node is not reached, again in a minute: %s" % error, flush=True)
        if "--once" in sys.argv:
            return
        requested.wait(10 if relinking else 60)


if __name__ == "__main__":
    main()
