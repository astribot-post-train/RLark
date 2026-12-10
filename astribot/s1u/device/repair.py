"""The robot's repair pipeline (user 12-02): what the cameras' own ladder (cameras.py) and the power convergence
(power.py) did not bring back is repaired step by step, each step recorded with what the robot showed at it, and the
site called once no step helped. It runs inside the power service, which holds the driver and the motors.

A fault is, from the Node as watched (power.watch: a change is seen within a moment):
    camera     rlark.io/camera-state stuck: the cameras' ladder (driver restarts, the USB reset) gave up on one
    self-check rlark.io/self-check-state failed, while the cameras' ladder is not still at work (camera-state
               recovering): the device layer's check of joints, grippers, driver, cameras
    hardware   the vendor's codes of level 2 other than power.WARNINGS (power.Power.summary() fault)
    control    the vendor's control process does not answer while the robot is wanted home (CONTROL_GONE): the reboot
               is its first step
    driver     the power convergence started the driver DRIVER_ATTEMPTS times and it never stayed up (DRIVER_DOWN, an
               EtherCAT timeout that only a power cycle clears): the power step is its first, starting it again being
               what did not help
The steps, each tried once, in order, from the first (or from the one after the step that last repaired the robot,
when the fault comes back within REPEAT_SECONDS):
    driver     the robot's driver stopped (the arms sink for S1U_DRIVER_STOP_SECONDS), started, the camera driver
               restarted
    power      the driver stopped, the motors off for POWER_OFF_SECONDS, on, the driver started, the camera driver
               restarted
    reboot     the driver and motors down, then the vendor's 重启 (the Orin, then this x86): the USB of every camera
               is powered anew. The first step when every camera given up is off the Orin's USB or cannot be
               restarted for the Orin's vendor service (BEYOND_DRIVER) and nothing else is wrong
    call       the robot calls for someone (GET /power "calling", the red lamp and the voice) until the fault is gone or a
               person ends the call at RLark (its call button pressed on and off): then it is quiet, the fault still
               marked (acknowledged) until it is gone
After each step the fault is looked at again once the cameras had MIN_VERIFY_SECONDS to come back and the self-check
has run since the step, at the latest after VERIFY_SECONDS (REBOOT_VERIFY_SECONDS for a reboot): gone, the robot is
repaired; still there, the next step.

The robot is only touched while no maintenance holds it and its emergency stop is not pressed: otherwise the pipeline
waits and says why. A Run that holds it is no reason to wait (user 12-10: RLark's own work waits for no Run): a step
takes the robot from the Run (its claim withheld), waits for the device layer to end its session, and gives it back
after. A self-check
that failed while the robot could not be touched (an emergency stop fails its powered items) must run again before a
step is taken for it alone. A robot not wanted ready (powered off at RLark) gets no driver, power or reboot step: it
calls at once.

What happened is the Node's annotation rlark.io/repair ({phase, cause, steps: [{step, at, ended_at, result, evidence}],
waiting, history: the last pipelines in brief}) and label rlark.io/repair-state (idle | acting | verifying | waiting |
repaired | called | acknowledged), an Event for each step, and every pipeline that ended (its fault gone, a call's
too), in full, a line of S1U_REPAIR_LOG on the host (the last HISTORY_LINES), kept through reboots.
"""
import json
import os
import threading
import time
from pathlib import Path

STEPS = ("driver", "power", "reboot", "call")
FAULT_PERSIST_SECONDS = 15.0  # hardware and self-check faults must stay this long: a blip is none
MIN_VERIFY_SECONDS = 45.0  # a camera driver restart blanks the cameras for about 25 s
VERIFY_SECONDS = 150.0  # covers the self-check's minute after the cameras are back
REBOOT_VERIFY_SECONDS = 480.0  # the Orin and the x86 boot, the cameras' first 90 s, the first powered self-check
REPEAT_SECONDS = 1800.0
HISTORY_LINES, HISTORY_BRIEF = 200, 5
EVIDENCE_CHARACTERS = 1200
CAMERA_SERVICE = "/astribot_system_monitor/camera_control_command"
STATE, ANNOTATION = "rlark.io/repair-state", "rlark.io/repair"
# How the cameras' ladder begins its reason for a camera off the Orin's USB and for the Orin's vendor service away
# (cameras.NO_DEVICE, NO_SERVICE): neither the robot's driver nor its motors bring such a camera back.
BEYOND_DRIVER = ("Orin 的 USB 上没有这路相机", "相机驱动重启不了")
# The vendor's control process (power.CONTROL_PORT), which every movement goes through, not answering while the robot is
# wanted home: a restart of the driver does not bring it back (12-04, s1u-054), the vendor's restart of the robot does.
CONTROL_GONE = "the vendor's control process does not answer"
DRIVER_DOWN = "the driver does not stay up"
DRIVER_ATTEMPTS = 3


def beyond_driver(annotations):
    """Whether every camera the ladder gave up is BEYOND_DRIVER."""
    try:
        cameras = json.loads(annotations.get("rlark.io/cameras", "{}")).get("cameras", {}).values()
    except ValueError:
        return False
    stuck = [camera for camera in cameras if camera.get("step") == 3 and camera.get("state") != "ok"]
    return bool(stuck) and all((camera.get("last_result") or "").startswith(BEYOND_DRIVER) for camera in stuck)


def evidence(power, annotations):
    """What the robot shows now, for the record of a step: the cameras that are not ok, the self-check's failures,
    the vendor's error codes."""
    found = {}
    try:
        cameras = json.loads(annotations.get("rlark.io/cameras", "{}")).get("cameras", {})
        found["cameras"] = {view: {key: camera.get(key) for key in ("state", "last_result", "diagnosis")}
                            for view, camera in cameras.items() if camera.get("state") != "ok"}
    except ValueError:
        pass
    try:
        found["self_check"] = json.loads(annotations.get("rlark.io/self-check", "{}")).get("failed", [])
    except ValueError:
        pass
    found["errors"] = power.state()["errors"]
    text = json.dumps({key: value for key, value in found.items() if value}, ensure_ascii=False)
    return text[:EVIDENCE_CHARACTERS]


def self_checked_at(annotations):
    try:
        return json.loads(annotations.get("rlark.io/self-check", "{}")).get("checked_at") or 0.0
    except ValueError:
        return 0.0


class Repair:
    """``power``: power.Power; ``restart_cameras()`` restarts the vendor's camera driver; ``event(reason, message,
    kind)`` tells the Node; ``record``: the host's file of the pipeline under way (None: in memory); ``log``: the
    host's file of the pipelines that ended; ``refusal()``: why the robot may not be touched now, or ""."""

    def __init__(self, power, restart_cameras, event, refusal, record=None, log=None, wall=time.time,
                 sleep=time.sleep):
        self.power, self.restart_cameras, self.event, self.refusal = power, restart_cameras, event, refusal
        self.record, self.log, self.wall, self.sleep = record, log, wall, sleep
        self.fault_since = None
        self.refused_at = 0.0  # when the robot was last found under a fault and not to be touched
        self.now = dict(phase="idle", cause="", steps=[], waiting="", started_at=None, history=[])
        self.last = None  # the step that last repaired the robot and when: (index, at)
        if record is not None and record.exists():
            kept = json.loads(record.read_text())
            self.now, self.last = kept["now"], kept["last"] and tuple(kept["last"])
            if self.now["phase"] == "acting":  # this service restarted under a step: judged as any
                self.now["steps"][-1].update(ended_at=self.wall(), result="the power service restarted during it")
                self.now["phase"] = "verifying"
        self.saving = threading.Lock()  # the step's thread writes too

    def save(self):
        if self.record is None:
            return
        with self.saving:
            self.record.with_suffix(".new").write_text(json.dumps(dict(now=self.now, last=self.last), ensure_ascii=False))
            os.replace(self.record.with_suffix(".new"), self.record)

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
        if self.power.pose and self.power.pose.waiting == "control_unknown":
            causes.append(CONTROL_GONE)
        if self.power.tried == "driver_on" and self.power.attempts >= DRIVER_ATTEMPTS:
            causes.append(DRIVER_DOWN)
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
        raw_cause = self.fault(labels)
        if raw_cause and self.refusal():
            self.refused_at = self.wall()
        if not raw_cause:
            self.fault_since = None
            cause = ""
        elif labels.get("rlark.io/camera-state") == "stuck":
            cause = raw_cause
        else:
            now = self.wall()
            if self.fault_since is None:
                self.fault_since = now
            cause = raw_cause if now - self.fault_since >= FAULT_PERSIST_SECONDS else ""
        phase = self.now["phase"]
        if phase in ("idle", "repaired") and cause:
            first = self.last[0] + 1 if self.last and self.wall() - self.last[1] < REPEAT_SECONDS else 0
            # Stopping the driver and the motors takes the cameras that work away and brings no such camera back
            # (12-03: ten robots, the working cameras of some reset and called faulty for it): the reboot at once.
            if "hardware errors" not in cause and (beyond_driver(annotations) or cause == CONTROL_GONE):
                first = max(first, STEPS.index("reboot"))
            if cause == DRIVER_DOWN:
                first = max(first, STEPS.index("power"))
            self.begin(cause, min(first, len(STEPS) - 1), labels, annotations)
        elif phase == "waiting":
            self.next(labels, annotations) if cause else self.end("repaired", labels, annotations)
        elif phase == "verifying":
            step = self.now["steps"][-1]
            if self.settled(labels, annotations, step):
                # Cameras still on their own ladder when the time is up have not come back: no repair.
                if not cause and labels.get("rlark.io/camera-state") == "recovering":
                    cause = "cameras still without frames"
                if cause:
                    step["verdict"] = "fault remains: %s" % cause
                    self.event("RepairStepFailed", "%s did not repair it: %s; %s" % (
                        step["step"], cause, evidence(self.power, annotations)), "Warning")
                    self.now["next"] = STEPS.index(step["step"]) + 1
                    self.next(labels, annotations)
                else:
                    self.end("repaired", labels, annotations)
        elif phase in ("called", "acknowledged") and not cause:
            self.end("repaired", labels, annotations)
        if json.dumps(self.now) != before:
            self.save()

    def begin(self, cause, first, labels, annotations):
        self.now.update(phase="waiting", cause=cause, steps=[], waiting="", started_at=self.wall(), next=first)
        self.event("RepairStarted", "%s: %s" % (cause, evidence(self.power, annotations)), "Warning")
        self.next(labels, annotations)

    def next(self, labels, annotations):
        """The next step started, or why it waits."""
        index = self.now["next"]
        if STEPS[index] != "call":
            if self.power.desired != "ready":
                self.now["steps"].append(dict(step=STEPS[index], at=self.wall(), ended_at=self.wall(),
                                              result="skipped: wanted %s" % self.power.desired, evidence=""))
                self.now["next"] = STEPS.index("call")
                return self.next(labels, annotations)
            refused = self.refusal() or (
                "the self-check runs again: it failed while the robot was not to be touched"
                if self.now["cause"] == "self-check failed" and 0 < self_checked_at(annotations) <= self.refused_at else "")
            if refused:
                self.now.update(phase="waiting", waiting=refused)
                return
        step = dict(step=STEPS[index], at=self.wall(), ended_at=None, result="",
                    evidence=evidence(self.power, annotations))
        self.now["steps"].append(step)
        self.now.update(waiting="")
        if step["step"] == "call":
            step.update(ended_at=self.wall(), result="called")
            self.now["phase"] = "called"
            self.event("RepairCalled", "no step repaired it (%s): someone is called to the robot" % self.now["cause"], "Warning")
            return
        self.now["phase"] = "acting"
        self.event("RepairStep", "%s for %s" % (step["step"], self.now["cause"]), "Normal")
        threading.Thread(target=self.act, args=(step,), daemon=True).start()

    def act(self, step):
        """One step of the driver and motors; the convergence and the socket's buttons wait meanwhile (repairing)."""
        power = self.power
        power.repairing = step["step"]
        power.mirror()  # taken from the Run that holds the robot
        with power.lock:  # a press or a convergence step under way ends first
            pass
        result = "done"
        try:
            power.release(self.sleep)
            failed = power.lower(step["step"] in ("power", "reboot"), self.sleep)
            if failed:
                raise RuntimeError(failed)
            if step["step"] == "reboot":
                # The x86 goes down with this service; the next one verifies, and the convergence brings it up.
                power.send("restart")
                result = "reboot asked"
            else:
                status, answer = power.bring_up(self.sleep)
                if status != 200:
                    raise RuntimeError(answer.get("reason") or answer["detail"])
                self.restart_cameras()
        except Exception as error:  # the vendor's service, or a step that did not take: recorded, and judged as any
            result = "failed: %s" % error
        finally:
            power.repairing = ""
            power.mirror()
            power.changed.set()
        step.update(ended_at=self.wall(), result=result)
        self.now["phase"] = "verifying"
        self.save()

    def end(self, phase, labels, annotations):
        if self.now["steps"]:
            repaired_by = self.now["steps"][-1]["step"]
            # A fault gone while the site was called (a fault code that comes and goes, s1u-291 12-03) is no
            # repair: back within REPEAT_SECONDS it is called again at once, and the driver, the motors and the
            # robot are not cycled every half hour for a fault none of them repairs.
            self.last = (STEPS.index(repaired_by) - 1 if repaired_by == "call" else STEPS.index(repaired_by), self.wall())
            self.event("Repaired", "after %s: %s" % (repaired_by, self.now["cause"]), "Normal")
        self.now["phase"] = phase
        self.write_log()

    def write_log(self):
        brief = dict(started_at=self.now["started_at"], cause=self.now["cause"], phase=self.now["phase"],
                     steps=[step["step"] for step in self.now["steps"]])
        self.now["history"] = (self.now["history"] + [brief])[-HISTORY_BRIEF:]
        if self.log is None:
            return
        lines = self.log.read_text().splitlines()[-(HISTORY_LINES - 1):] if self.log.exists() else []
        whole = {key: value for key, value in self.now.items() if key != "history"}
        self.log.with_suffix(".new").write_text("\n".join(lines + [json.dumps(whole, ensure_ascii=False)]) + "\n")
        os.replace(self.log.with_suffix(".new"), self.log)

    def calling(self):
        return self.now["phase"] == "called"

    def acknowledge(self):
        """A person ended the call at RLark (the call button pressed off): quiet from now on, the fault still marked
        (acknowledged) until it is gone; a fault after it calls again."""
        if self.now["phase"] != "called":
            return
        self.now["phase"] = "acknowledged"
        self.event("RepairCallAcknowledged", "the call was ended at RLark; the fault stays marked: %s" % self.now["cause"], "Normal")
        self.save()

    def report(self):
        return {key: value for key, value in self.now.items() if key != "next"}
