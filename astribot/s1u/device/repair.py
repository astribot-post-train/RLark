"""The robot's repair pipeline, run inside the power service, which holds the driver and the motors: what the cameras'
ladder (cameras.py) and the power convergence (power.py) did not bring back is repaired step by step, each step
recorded with what the robot showed at it, and the site called once no step helped; the whole description is
astribot/docs/s1u-robot.md.

A fault (fault): a stuck camera, a failed self-check, the vendor's error codes, its control process gone while the
robot is wanted home, a driver that does not stay up, or a joint past its limit. The STEPS, each tried once, from the
driver step (from the one after the step that last repaired the robot when the fault is back within REPEAT_SECONDS;
the cause decides a later first step): limit, driver, power, reboot, call. After each step the fault is judged again
once the cameras and the self-check had their time (settled). The robot is touched only while no maintenance holds it
and its emergency stop is not pressed; a Run that holds it is taken from it meanwhile. A robot not wanted ready calls
at once. What happened is the Node's annotation rlark.io/repair and label rlark.io/repair-state (idle | acting |
verifying | waiting | repaired | called | acknowledged), an Event for each step, and every pipeline that ended a line
of the host's log (the last HISTORY_LINES).
"""
import json
import math
import re
import threading
import time
from pathlib import Path

import kube
from camera_recovery import NO_DEVICE, NO_SERVICE

STEPS = ("limit", "driver", "power", "reboot", "call")
VENDOR_CONFIG = Path("/vendor-config")  # the host's /etc/astribot_config/controller_config_s1
LIMIT_KEPT = Path("/state/limit-kept.json")  # the vendor's file as it was while the limit step has it widened
LIMIT_SLACK = 0.1  # rad past where the joint stands: the driver's own check lets it be some 0.03 past its limit
HOME_SECONDS = 60.0
FAULT_PERSIST_SECONDS = 15.0  # hardware and self-check faults must stay this long: a blip is none
MIN_VERIFY_SECONDS = 45.0  # a camera driver restart blanks the cameras for about 25 s
VERIFY_SECONDS = 150.0  # covers the self-check's minute after the cameras are back
REBOOT_VERIFY_SECONDS = 480.0  # the Orin and the x86 boot, the cameras' first 90 s, the first powered self-check
REBOOT_SECONDS = 300.0  # the vendor restarts the Orin, then the x86, within this long of its answer
REPEAT_SECONDS = 1800.0
HISTORY_LINES, HISTORY_BRIEF = 200, 5
EVIDENCE_CHARACTERS = 1200
STATE, ANNOTATION = "rlark.io/repair-state", "rlark.io/repair"
# How the cameras' ladder begins its reason for a camera off the Orin's USB and for the Orin's vendor service away:
# neither the robot's driver nor its motors bring such a camera back.
BEYOND_DRIVER = tuple(reason.split("（")[0] for reason in (NO_DEVICE, NO_SERVICE))
# The vendor's control process (power.CONTROL_PORT), which every movement goes through, not answering while the robot is
# wanted home: a restart of the driver does not bring it back, the vendor's restart of the robot does.
CONTROL_GONE = "the vendor's control process does not answer"
DRIVER_DOWN = "the driver does not stay up"
DRIVER_ATTEMPTS = 3


def noted(annotations, name):
    """The JSON object of the Node's annotation ``name``, empty before it was first written."""
    return json.loads(annotations.get(name, "{}"))


def failing_cameras(annotations):
    return {view: camera for view, camera in noted(annotations, "rlark.io/cameras").get("cameras", {}).items()
            if camera.get("state") != "ok"}


def beyond_driver(annotations):
    """Whether every camera the ladder gave up is BEYOND_DRIVER."""
    stuck = [camera for camera in failing_cameras(annotations).values() if camera.get("step") == 3]
    return bool(stuck) and all((camera.get("last_result") or "").startswith(BEYOND_DRIVER) for camera in stuck)


def evidence(power, annotations):
    """What the robot shows now, for the record of a step: the cameras that are not ok, the self-check's failures,
    the vendor's error codes."""
    found = dict(cameras={view: {key: camera.get(key) for key in ("state", "last_result", "diagnosis")}
                          for view, camera in failing_cameras(annotations).items()},
                 self_check=noted(annotations, "rlark.io/self-check").get("failed", []),
                 errors=power.state()["errors"])
    text = json.dumps({key: value for key, value in found.items() if value}, ensure_ascii=False)
    return text[:EVIDENCE_CHARACTERS]


def self_checked_at(annotations):
    return noted(annotations, "rlark.io/self-check").get("checked_at") or 0.0


def lower(power, power_off, sleep):
    failed = power.lower(power_off, sleep)
    if failed:
        raise RuntimeError(failed)


def bring_up(power, sleep):
    status, answer = power.bring_up(sleep)
    if status != 200:
        raise RuntimeError(answer.get("reason") or answer["detail"])


def put_back():
    """The vendor's controller config as it was before the limit step widened it, also after this service restarted
    under the step."""
    if LIMIT_KEPT.exists():
        kept = json.loads(LIMIT_KEPT.read_text())
        Path(kept["path"]).write_text(kept["text"])
        LIMIT_KEPT.unlink()


def bring_back(power, sleep):
    """The joint past its limit moved back (the limit step): the driver refuses to start with it there, and no restart
    or power cycle moves it."""
    part, joint, position = power.past_limit
    path = VENDOR_CONFIG / ("%s.yaml" % part)
    text = path.read_text()
    key = "joint_upper_position:\n" if position > 0 else "joint_lower_position:\n"
    head, rest = text.split(key, 1)
    lines = rest.split("\n")
    lines[joint] = re.sub(r"-?[\d.]+$", "%.3f" % (position + math.copysign(LIMIT_SLACK, position)), lines[joint])
    LIMIT_KEPT.write_text(json.dumps(dict(path=str(path), text=text)))
    try:
        path.write_text(head + key + "\n".join(lines))
        lower(power, False, sleep)
        bring_up(power, sleep)
        move_home(power, sleep)
    finally:
        put_back()
    lower(power, False, sleep)  # started anew under the limit put back
    bring_up(power, sleep)


def move_home(power, sleep):
    """The home movement within HOME_SECONDS, an exception unless the robot arrives."""
    until = time.monotonic() + HOME_SECONDS
    status, answer = power.pose.check(take=True)
    while status != 200 and time.monotonic() < until:  # the vendor's control builds its robot after a start
        sleep(1.0)
        status, answer = power.pose.check(take=True)
    if status != 200:
        raise RuntimeError("home: %s" % answer["reason"])
    power.pose.start(answer["before"], take=True)
    while power.pose.moving and time.monotonic() < until:
        sleep(0.1)
    report = power.pose.report or {}
    if report.get("phase") != "arrived":
        raise RuntimeError("home: %s %s" % (report.get("phase"), report.get("reason")))


class Repair:
    """``power``: power.Power; ``restart_cameras()`` restarts the vendor's camera driver; ``event(reason, message,
    kind)`` tells the Node; ``record``: the host's file of the pipeline under way; ``log``: the host's file of the
    pipelines that ended; ``refusal()``: why the robot may not be touched now, or ""."""

    def __init__(self, power, restart_cameras, event, refusal, record, log, wall=time.time, sleep=time.sleep):
        self.power, self.restart_cameras, self.event, self.refusal = power, restart_cameras, event, refusal
        self.record, self.log, self.wall, self.sleep = record, log, wall, sleep
        self.fault_since = None
        self.refused_at = 0.0  # when the robot was last found under a fault and not to be touched
        self.now = dict(phase="idle", cause="", steps=[], waiting="", started_at=None, history=[])
        self.last = None  # the step that last repaired the robot and when: (index, at)
        self.saving = threading.Lock()  # the step's thread writes too
        if record.exists():
            kept = json.loads(record.read_text())
            self.now, self.last = kept["now"], kept["last"] and tuple(kept["last"])
            if self.now["phase"] == "acting":  # this service restarted under a step: judged as any
                step = self.now["steps"][-1]
                step.update(ended_at=self.wall(), result=step["result"] or "the power service restarted during it")
                self.now["phase"] = "verifying"
        put_back()  # a limit step this service was stopped under

    def save(self):
        with self.saving:
            kube.replace(str(self.record), json.dumps(dict(now=self.now, last=self.last), ensure_ascii=False))

    def fault(self, labels):
        """Why the robot needs repair now, or ""."""
        causes = []
        camera, check = labels.get("rlark.io/camera-state"), labels.get("rlark.io/self-check-state")
        if camera == "stuck":
            causes.append("camera stuck")
        if check == "failed" and camera != "recovering":
            causes.append("self-check failed")
        if self.power.summary() == "fault":
            causes.append("hardware errors %s" % ",".join(self.power.state()["errors"]))
        if self.power.pose.waiting == "control_unknown":
            causes.append(CONTROL_GONE)
        if self.power.tried == "driver_on" and self.power.attempts >= DRIVER_ATTEMPTS:
            causes.append(DRIVER_DOWN)
        if self.power.past_limit:
            causes.append("%s joint %d at %.3f is past its limit" % self.power.past_limit)
        return "; ".join(causes)

    def settled(self, labels, annotations, step):
        """Whether the step's effect can be judged: the cameras had their time and are not mid-ladder, and the
        self-check, if it failed, has run again since the step."""
        since = self.wall() - step["ended_at"]
        limit = REBOOT_VERIFY_SECONDS if step["step"] == "reboot" else VERIFY_SECONDS
        if since >= limit:
            return True
        if since < MIN_VERIFY_SECONDS or labels.get("rlark.io/camera-state") == "recovering":
            return False
        return labels.get("rlark.io/self-check-state") != "failed" or self_checked_at(annotations) > step["ended_at"]

    def tick(self, labels, annotations):
        """One look; the steps themselves run on a thread of their own."""
        before = json.dumps(self.now)
        cause, phase = self.persisting(self.fault(labels), labels), self.now["phase"]
        if phase in ("idle", "repaired") and cause:
            self.begin(cause, self.first_step(cause, annotations), annotations)
        elif phase == "waiting" and cause:
            self.next(annotations)
        elif phase == "verifying":
            self.judge(cause, labels, annotations)
        elif phase in ("waiting", "called", "acknowledged") and not cause:
            self.end()
        if json.dumps(self.now) != before:
            self.save()

    def persisting(self, cause, labels):
        """The fault's ``cause`` once it stayed FAULT_PERSIST_SECONDS, at once for a camera its ladder gave up; else ""."""
        if not cause:
            self.fault_since = None
            return ""
        now = self.wall()
        if self.refusal():
            self.refused_at = now
        if labels.get("rlark.io/camera-state") == "stuck":
            return cause
        if self.fault_since is None:
            self.fault_since = now
        return cause if now - self.fault_since >= FAULT_PERSIST_SECONDS else ""

    def first_step(self, cause, annotations):
        """The index of the step a pipeline for ``cause`` begins with."""
        if self.power.past_limit:
            return STEPS.index("limit")
        came_back = self.last and self.wall() - self.last[1] < REPEAT_SECONDS
        first = self.last[0] + 1 if came_back else STEPS.index("driver")
        if cause == DRIVER_DOWN:
            first = max(first, STEPS.index("power"))
        # Stopping the driver and the motors takes the cameras that work away and brings no such camera back: the
        # reboot at once.
        if "hardware errors" not in cause and (beyond_driver(annotations) or cause == CONTROL_GONE):
            first = max(first, STEPS.index("reboot"))
        return min(first, STEPS.index("call"))

    def judge(self, cause, labels, annotations):
        """The last step's effect, once it can be told (settled): the robot repaired, or the next step."""
        step = self.now["steps"][-1]
        if not self.settled(labels, annotations, step):
            return
        # Cameras still on their own ladder when the time is up have not come back: no repair.
        if not cause and labels.get("rlark.io/camera-state") == "recovering":
            cause = "cameras still without frames"
        if not cause:
            return self.end()
        step["verdict"] = "fault remains: %s" % cause
        self.event("RepairStepFailed", "%s did not repair it: %s; %s" % (
            step["step"], cause, evidence(self.power, annotations)), "Warning")
        self.now["next"] = STEPS.index(step["step"]) + 1
        self.next(annotations)

    def begin(self, cause, first, annotations):
        self.now.update(phase="waiting", cause=cause, steps=[], waiting="", started_at=self.wall(), next=first)
        self.event("RepairStarted", "%s: %s" % (cause, evidence(self.power, annotations)), "Warning")
        self.next(annotations)

    def next(self, annotations):
        """The next step started, or why it waits."""
        name = STEPS[self.now["next"]]
        if name != "call" and self.power.desired != "ready":
            self.now["steps"].append(dict(step=name, at=self.wall(), ended_at=self.wall(),
                                          result="skipped: wanted %s" % self.power.desired, evidence=""))
            self.now["next"], name = STEPS.index("call"), "call"
        refused = "" if name == "call" else self.refusal() or self.outdated_check(annotations)
        if refused:
            self.now.update(phase="waiting", waiting=refused)
            return
        step = dict(step=name, at=self.wall(), ended_at=None, result="", evidence=evidence(self.power, annotations))
        self.now["steps"].append(step)
        self.now.update(waiting="")
        if name == "call":
            step.update(ended_at=self.wall(), result="called")
            self.now["phase"] = "called"
            self.event("RepairCalled", "no step repaired it (%s): someone is called to the robot" % self.now["cause"],
                       "Warning")
            return
        self.now["phase"] = "acting"
        self.event("RepairStep", "%s for %s" % (name, self.now["cause"]), "Normal")
        threading.Thread(target=self.act, args=(step,), daemon=True).start()

    def outdated_check(self, annotations):
        """Why the self-check's failure is no cause for a step yet, or ""."""
        if self.now["cause"] == "self-check failed" and 0 < self_checked_at(annotations) <= self.refused_at:
            return "the self-check runs again: it failed while the robot was not to be touched"
        return ""

    def act(self, step):
        """One step of the driver and motors; the convergence and the socket's buttons wait meanwhile (repairing)."""
        power = self.power
        power.repairing = step["step"]
        power.mirror()  # taken from the Run that holds the robot
        with power.lock:  # a press or a convergence step under way ends first
            pass
        try:
            power.release(self.sleep)
            result = self.perform(step)
        except Exception as error:  # the vendor's service, or a step that did not take: recorded, and judged as any
            result = "failed: %s" % error
        finally:
            power.repairing = ""
            power.mirror()
            power.changed.set()
        step.update(ended_at=self.wall(), result=result)
        self.now["phase"] = "verifying"
        self.save()

    def perform(self, step):
        """What ``step`` does to the driver and motors, and its result."""
        power = self.power
        if step["step"] == "limit":
            bring_back(power, self.sleep)
            return "done"
        if step["step"] == "reboot":
            # The x86 goes down with this service; the next one verifies, and the convergence brings it up.
            lower(power, True, self.sleep)
            power.send("restart")
            step["result"] = "reboot asked"
            self.save()
            # Kept down until then: motors powered up meanwhile would be cut under a robot coming up.
            self.sleep(REBOOT_SECONDS)
            return "reboot asked"
        lower(power, step["step"] == "power", self.sleep)
        bring_up(power, self.sleep)
        self.restart_cameras()
        return "done"

    def end(self):
        """The fault is gone."""
        if self.now["steps"]:
            repaired_by = self.now["steps"][-1]["step"]
            # A fault gone while the site was called (a fault code that comes and goes) is no repair: back within
            # REPEAT_SECONDS it is called again at once, not cycled every half hour by steps that do not repair it.
            repaired = STEPS.index("reboot" if repaired_by == "call" else repaired_by)
            self.last = (repaired, self.wall())
            self.event("Repaired", "after %s: %s" % (repaired_by, self.now["cause"]), "Normal")
        self.now["phase"] = "repaired"
        self.write_log()

    def write_log(self):
        brief = dict(started_at=self.now["started_at"], cause=self.now["cause"], phase=self.now["phase"],
                     steps=[step["step"] for step in self.now["steps"]])
        self.now["history"] = (self.now["history"] + [brief])[-HISTORY_BRIEF:]
        lines = self.log.read_text().splitlines()[-(HISTORY_LINES - 1):] if self.log.exists() else []
        whole = {key: value for key, value in self.now.items() if key != "history"}
        kube.replace(str(self.log), "\n".join(lines + [json.dumps(whole, ensure_ascii=False)]) + "\n")

    def calling(self):
        return self.now["phase"] == "called"

    def acknowledge(self):
        """A person ended the call at RLark (the call button pressed off): quiet from now on, the fault still marked
        (acknowledged) until it is gone; a fault after it calls again."""
        if not self.calling():
            return
        self.now["phase"] = "acknowledged"
        self.event("RepairCallAcknowledged", "the call was ended at RLark; the fault stays marked: %s" % self.now["cause"], "Normal")
        self.save()

    def report(self):
        return {key: value for key, value in self.now.items() if key != "next"}
