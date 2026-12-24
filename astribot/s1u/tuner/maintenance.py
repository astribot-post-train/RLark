"""The robot's maintenance, one at a time, under a lease on the host (/run/rlark/s1u/maintenance) that the power service
follows (convergence.py: the robot lowered to CEILING[kind] and kept from sessions, then brought back to its desired
state)."""
import glob
import json
import os
import time
from typing import NamedTuple, Optional

import kube
import node_host

# What became of each kind of restart: kubelet's for the node profile, the one a person asks for with the label REQUEST
# (restart_request.py), the station operator's: {"kind", "profile": what it is for, "was": what running(kind) read when
# it was asked for, "at", "attempts", "said", "done": when it was seen done, "failed": why it was refused or given up,
# and is not tried again}.
RESTART, REQUESTED = "rlark.io/node-profile-restart", "rlark.io/restart-request-state"
OPERATOR_RESTART_STATE = "station.rlark.io/operator-restart-state"
ATTEMPTS, RESTART_SECONDS = 3, 300  # tries of a restart that does not happen, and how long one may take
# Where the robot is with a maintenance on its Node, and what each kind lowers the robot to while its lease is held (the
# power service's desired states).
MAINTENANCE = "rlark.io/maintenance"
CEILING = {"host": "off", "kubelet": "powered", "payload": "ready", "clock": "powered"}
# The robot is lowered for the clock's jump beyond this; a smaller offset is jumped once its driver is stopped anyway.
STEP_SECONDS = 0.1
CLOCK_SECONDS = 120  # the clock is jumped within this long of the driver's stop (it measures every 16 s)
LEASE_SECONDS = 600  # a lease this container has not renewed for this long is over: the tuner is gone
LOWER_SECONDS, LOWER_PASS_SECONDS = 300, 90  # the robot comes down within this long; waited for in one pass
PAYLOAD_SECONDS = 600  # the Orin container switches its payloads within this long
FAILED_SECONDS = 3600  # a maintenance nobody asked for that failed short of its restart is begun again this long after
POWER_STATE, ORIN_ALL = "rlark.io/power-state", "s1u.rlark.io/orin"  # the power service's and the Orin container's


class Work(NamedTuple):
    """A maintenance the robot needs."""
    kind: str  # of CEILING
    of: str  # what tells this maintenance from another
    why: str
    record: str = ""  # a restart's: the annotation of its attempts, and
    key: str = ""  # what it is for (the profile, the request)

    @property
    def asked_for(self):
        """Whether a person or the station operator asked for it."""
        return self.record in (REQUESTED, OPERATOR_RESTART_STATE)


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
    records: dict  # each restart's record by its annotation
    request: Optional[str]  # the restart a person asks for, and the annotation of its record
    request_record: str
    profile: str  # the digest of the node profile and its specification
    source: str  # the site's time source
    now: float

    @property
    def labels(self):
        return self.metadata["labels"]

    @property
    def annotations(self):
        return self.metadata["annotations"]


class Attempt(NamedTuple):
    """Whether a restart is tried now. Neither: one asked for already may still happen."""
    record: Optional[dict] = None  # to keep on the Node, when it is
    over: str = ""  # why it is not tried any more


def lease(**held):
    """The tuner's word to the robot's power service, on the host: the lease of a maintenance (kind, of, power: what
    the robot is lowered to, why, held: whether it has been taken, since), or that there is none."""
    told = dict(dict(kind=""), **held, until=time.time() + LEASE_SECONDS)
    kube.replace(f"{node_host.HOST}/maintenance", json.dumps(told) + "\n")


def lowered(kind, sleep=time.sleep):
    """Why the robot is not down yet for a restart of ``kind`` after LOWER_PASS_SECONDS, "" once it is: the power
    service stops the driver at once when it reads the lease, and the motors once the arms have sunk."""
    until = time.monotonic() + LOWER_PASS_SECONDS
    while True:
        up = node_host.host("up", kind, quiet=True)[1].strip()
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
    """The Attempt at the restart of ``kind`` this ``profile`` needs. ``record`` is the last attempt's, ``current`` what
    running(kind) reads now."""
    if record.get("kind") != kind or record.get("profile") != profile:
        record = dict(kind=kind, profile=profile, attempts=0)
    elif record["was"] != current:
        return Attempt(over="it was restarted for this profile and the rules still do not hold")
    elif now - record["at"] < RESTART_SECONDS:
        return Attempt()
    elif record["attempts"] >= ATTEMPTS:
        return Attempt(over="%d attempts did not restart it; the last said: %s" % (
            record["attempts"], record.get("said")))
    return Attempt(dict(record, was=current, at=now, attempts=record["attempts"] + 1))


def paused():
    """Why the tuner begins no maintenance of its own, or ''."""
    return "the Addon's parameter rollout is paused" if os.environ["S1U_NODE_ROLLOUT"] == "paused" else ""


def kubelet_restart(seen):
    """The restart of kubelet the node profile needs, where the robot may restart it by itself, or None."""
    if seen.value != "kubelet-restart-required" or os.environ["S1U_NODE_REBOOT"] != "idle":
        return None
    return Work("kubelet", "kubelet %s" % seen.profile, "restarting kubelet for its node profile",
                RESTART, seen.profile)


def orin_switches(orin):
    """What the Orin container waits to switch to, by its state ``orin``."""
    switching = sorted("%s %s" % (payload, versions["wanted"]) for payload, versions in orin.get("payloads", {}).items()
                       if versions.get("running") not in (None, versions["wanted"]))
    if orin.get("power_mode", "0000") != "0000":
        switching.append("the MAXN power mode")
    if orin.get("camera_timestamps") == "vendor":
        switching.append("the camera timestamps")
    return ", ".join(switching)


def own_maintenance(seen):
    """The Orin's switch or the clock's jump, where one is due, or None. A request that is done, waits or is refused
    holds neither back."""
    switching = orin_switches(kube.noted(seen.annotations, ORIN_ALL))
    if switching:
        return Work("payload", "Orin %s" % switching, "switching the Orin to %s" % switching)
    clocked = node_host.read_json(f"{node_host.HOST}/clock.json") if seen.source else {}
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
    motors on under attended powerOff. A Run using the robot is no reason: the power service takes it under the
    lease."""
    power = seen.labels.get(POWER_STATE)
    if not work.asked_for and work.kind != "clock" and paused():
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
        step = step._replace(retry=None)
    is_up = seen.labels.get(POWER_STATE) in ("powered", "ready")
    if step.where == "waiting" and work.kind == "host" and not is_up:
        # A restart of the robot is due and the robot is not up: it is not brought up meanwhile, only to be lowered
        # again for the restart. The lease is asked for and not held: nothing is lowered, nothing raised.
        lease(kind=work.kind, of=work.of, power=CEILING[work.kind], why="%s: %s" % (work.why, step.why), since=seen.now,
              held=False)
    elif step.where in ("none", "waiting", "failed"):
        lease()  # no maintenance holds the robot: its power service keeps it at its desired state
    told = "waiting: the node tuner's maintenance\n"  # to the Orin's container: may it switch a payload's version
    if work and work.kind == "payload":
        told = "allowed\n" if step.where == "acting" else "waiting: %s\n" % step.why
    kube.replace(f"{node_host.HOST}/rollout", told)
    return step


def take_or_renew(work, seen):
    """One step of ``work``: failed already, waiting to begin, or under its lease, taken here if it is not held yet."""
    attempt = Attempt()
    if work.record:
        # The robot is not lowered for a restart that happened and did not help, or did not happen three times.
        attempt = restart(work.kind, seen.records[work.record], work.key, running(work.kind), seen.now)
        if attempt.over:
            return Step("failed", attempt.over)
    before = kube.noted(seen.annotations, MAINTENANCE)
    failed_before = before.get("of") == work.of and before.get("state") == "failed"
    if failed_before and seen.now < before.get("retry", 0):
        return Step("failed", before["why"], retry=before["retry"])
    held = node_host.read_json(f"{node_host.HOST}/maintenance")
    under_way = held.get("of") == work.of and held.get("held")
    if not under_way:
        why = waiting_reason(work, seen)
        if why:
            return Step("waiting", why)
        held = dict(kind=work.kind, of=work.of, power=CEILING[work.kind], why=work.why, since=seen.now)
    step = under_lease(work, held, seen.now)
    # The restart is asked for under a held lease, of a robot that is down.
    return step._replace(attempt=attempt.record) if step.where == "acting" else step


def under_lease(work, held, now):
    """The lease ``held`` for ``work`` taken or renewed, and how far the robot is under it."""
    def failed(why):
        return Step("failed", why, retry=now + FAILED_SECONDS)

    lease(**{key: held[key] for key in ("kind", "of", "power", "why", "since")}, held=True)
    elapsed = now - held["since"]
    if work.kind == "payload":
        if elapsed > PAYLOAD_SECONDS:
            return failed("the Orin did not switch within %d s" % PAYLOAD_SECONDS)
        return Step("acting", work.why)
    up = lowered(work.kind)
    if up and elapsed > LOWER_SECONDS:
        return failed("the robot did not come down within %d s: %s" % (LOWER_SECONDS, up))
    if up:
        return Step("lowering", up)
    if work.kind == "clock" and elapsed > CLOCK_SECONDS:
        return failed("%s: not within %d s of the driver's stop" % (work.why, CLOCK_SECONDS))
    return Step("acting", work.why)
