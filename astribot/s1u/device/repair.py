"""The robot's repair pipeline, run inside the power service, which holds the driver and the motors: what the cameras'
ladder (cameras.py) and the power convergence (convergence.py) did not bring back is repaired step by step, each step
recorded with what the robot showed at it, and the site called once no step helped; the whole description is
astribot/docs/s1u-robot.md.

A fault (fault.py): a stuck camera, a failed self-check, the vendor's error codes, its control process gone while the
robot is wanted home, a driver that does not stay up, or a joint past its limit. The STEPS, each tried once, from the
driver step: limit (limit_step.py), driver, power, reboot, call; the ones that cannot help against the cause are passed
over (helping). The same kind of fault (KINDS) back within REPEAT_SECONDS goes on after the step that last repaired it;
back within REPEAT_CALLED_SECONDS of a pipeline whose steps ended in a call, it is called at once. After each step the
fault is judged again once the cameras and the self-check had their time (settled). A call names the parts (name_parts)
and ends once the robot showed no fault for CLEAR_SECONDS (cleared); a joint found past its limit under a call is still
moved back. The robot is touched only while no maintenance holds it and its emergency stop is not pressed; a Run that
holds it is taken from it meanwhile. A robot not wanted ready calls at once. What happened is the Node's annotation
rlark.io/repair and label rlark.io/repair-state (idle | acting | verifying | waiting | repaired | called |
acknowledged), an Event for each step, and every pipeline that ended a line of the host's log (repair_record.py).
"""
import json
import threading
import time

import limit_step
from camera_reasons import BEYOND_DRIVER, HANDS
from fault import (CAMERAS_DARK, CHECK_FAILED, CONTROL_GONE, DRIVER_DOWN, DRIVER_FELL, HARDWARE, ROBOT_FAILED, Fault,
                   all_stuck_for, camera_parts, fault_of, hardware_fault, self_checked_at)
from motors import joint_name, motor_of
from repair_record import CALL, CALLED, DRIVER, LIMIT, POWER, REBOOT, STEPS, evidence

FAULT_PERSIST_SECONDS = 15.0  # hardware and self-check faults must stay this long: a blip is none
MIN_VERIFY_SECONDS = 45.0  # a camera driver restart blanks the cameras for about 25 s
VERIFY_SECONDS = 420.0  # covers the cameras' HEALTHY_SECONDS until they count as back, and the self-check after it
REBOOT_VERIFY_SECONDS = 480.0  # the Orin and the x86 boot, the cameras' first 90 s, the first powered self-check
REBOOT_SECONDS = 300.0  # the vendor restarts the Orin, then the x86, within this long of its answer
REPEAT_SECONDS, REPEAT_CALLED_SECONDS = 1800.0, 86400.0
CLEAR_SECONDS = 300.0  # a call ends after this long without a fault: a silent motor or a bad link answers now and then
STATE, ANNOTATION = "rlark.io/repair-state", "rlark.io/repair"
# A person marked the Station for repair or disabled it, and may be at the robot.
STATION_MARK = "rlark.io/station-mark-set"
PAST_LIMIT_PART = "%s停在限位以外，驱动起不来：用手移回限位内，或人离开后解除 Station 的标记，由修复流程移回"


class Repair:
    """The pipeline of one ``robot`` (robot.Robot), its ``pose`` (pose.Pose) and its ``convergence``.
    ``record``: repair_record.Record, whose clock is this one's; ``restart_cameras()`` restarts the vendor's camera
    driver; ``event(reason, message, kind)`` tells the Node; ``refusal()``: why the robot may not be touched now, or
    ""."""

    def __init__(self, robot, pose, convergence, record, restart_cameras, event, refusal, sleep=time.sleep):
        self.robot, self.pose, self.convergence = robot, pose, convergence
        self.record, self.now, self.wall = record, record.now, record.wall
        self.restart_cameras, self.event, self.refusal, self.sleep = restart_cameras, event, refusal, sleep
        self.fault_since = self.clear_since = None
        self.refused_at = 0.0  # when the robot was last not to be touched, or not wanted ready
        limit_step.put_back()  # a limit step this service was stopped under

    def settled(self, labels, annotations, step):
        """Whether the step's effect can be judged: the driver is up, the cameras had their time and are not mid-ladder,
        and the self-check, if it failed, has run again since the step."""
        since = self.wall() - step["ended_at"]
        limit = REBOOT_VERIFY_SECONDS if step["step"] == "reboot" else VERIFY_SECONDS
        if since >= limit:
            return True
        if since < MIN_VERIFY_SECONDS or self.driver_missing() or labels.get("rlark.io/camera-state") == "recovering":
            return False
        return labels.get("rlark.io/self-check-state") != "failed" or self_checked_at(annotations) > step["ended_at"]

    def driver_missing(self):
        """Whether the robot is wanted ready and has no driver: a silent motor shows only seconds after its start."""
        return self.robot.desired.state == "ready" and not self.robot.monitor.state()["driver"]

    def would_show(self, labels):
        """Whether a fault would show now: the monitor speaks, no camera is still on the way back and, after hardware
        errors, the driver runs, under which alone some of them show."""
        state = self.robot.monitor.state()
        if not state["monitor"] or self.driver_missing() or labels.get("rlark.io/camera-state") == "recovering":
            return False
        shows_under_driver = self.now["silent"] or HARDWARE in self.record.fault.kinds
        return state["driver"] or not shows_under_driver

    def cleared(self, fault, labels):
        """Whether the robot has shown no ``fault`` for CLEAR_SECONDS in which one would have shown."""
        if fault or not self.would_show(labels):
            self.clear_since = None
            return False
        now = self.wall()
        self.clear_since = self.clear_since or now
        return now - self.clear_since >= CLEAR_SECONDS

    def tick(self, labels, annotations):
        """One look; the steps themselves run on a thread of their own."""
        before = json.dumps(self.now)
        seen = fault_of(self.robot.monitor, self.pose.home, self.convergence.up, labels, annotations)
        self.advance(self.persisting(seen, labels), self.cleared(seen, labels), labels, annotations)
        if json.dumps(self.now) != before:
            self.record.save()

    def advance(self, fault, cleared, labels, annotations):
        """The pipeline's next move against the ``fault`` that persists, or its end once the robot is ``cleared``."""
        phase = self.now["phase"]
        if phase in ("idle", "repaired") and fault:
            self.begin(fault, annotations)
        elif phase == "waiting" and fault:
            self.go_on(fault, self.now["next"], annotations)
        elif phase == "verifying":
            self.judge(fault, labels, annotations)
        elif phase in ("waiting", *CALLED) and cleared:
            self.end()
        elif phase == "called" and fault and self.limit_step_due(annotations):
            self.begin(fault, annotations)
        if self.now["phase"] in CALLED:
            self.add_to_call(fault, annotations)

    def persisting(self, fault, labels):
        """``fault`` once it stayed FAULT_PERSIST_SECONDS, at once for a camera its ladder gave up and for a silent
        motor, which may answer again before that and drop out under the driver started on it; else no fault."""
        now = self.wall()
        if self.refusal() or self.robot.desired.state != "ready":
            self.refused_at = now
        if not fault:
            self.fault_since = None
            return Fault()
        if labels.get("rlark.io/camera-state") == "stuck" or fault.silent_motors:
            return fault
        if self.fault_since is None:
            self.fault_since = now
        return fault if now - self.fault_since >= FAULT_PERSIST_SECONDS else Fault()

    def first_step(self, fault):
        """The index of the step a pipeline for ``fault`` begins with, were each to help."""
        if self.robot.monitor.past_limit:
            return LIMIT
        if fault.kind in self.record.tried:
            last, at = self.record.tried[fault.kind]
            if self.wall() - at < (REPEAT_CALLED_SECONDS if last == CALL else REPEAT_SECONDS):
                return last + 1
        return DRIVER

    def helping(self, first, fault, annotations):
        """The index of the first step, from the ``first`` on, that can help against ``fault``."""
        if fault.silent_motors:  # also before the limit step: no movement on a joint that can drop out
            return CALL
        if fault.only_cameras and all_stuck_for(annotations, HANDS):
            return CALL
        # Of what is beyond the driver, stopping it and the motors brings nothing back and takes the cameras that work
        # away.
        beyond_driver = all_stuck_for(annotations, BEYOND_DRIVER) or fault.kinds == {CONTROL_GONE}
        only_reboot = beyond_driver and fault.kinds.isdisjoint((HARDWARE, ROBOT_FAILED))
        useless = {
            LIMIT: not self.robot.monitor.past_limit,  # the joint was moved back by hand
            DRIVER: only_reboot or fault.kinds == {DRIVER_DOWN},
            # The motors' power is not the cameras': cutting it brings none back, and sinks the arms, at times past a
            # limit.
            POWER: only_reboot or fault.only_cameras,
            REBOOT: False}
        return next((step for step in range(first, CALL) if not useless[step]), CALL)

    def judge(self, fault, labels, annotations):
        """The last step's effect, once it can be told (settled): the robot repaired, or the next step."""
        step = self.now["steps"][-1]
        if not (fault.silent_motors or self.settled(labels, annotations, step)):
            return
        # Cameras still on their own ladder when the time is up have not come back: no repair.
        if not fault and labels.get("rlark.io/camera-state") == "recovering":
            fault = CAMERAS_DARK
        if not fault and not self.robot.monitor.state()["driver"]:
            if self.wall() - self.refused_at < VERIFY_SECONDS:
                return  # not started while not to be touched or not wanted ready: it has its time from then on
            fault = DRIVER_FELL
        if not fault:
            return self.end()
        step["verdict"] = "fault remains: %s" % fault
        self.event("RepairStepFailed", "%s did not repair it: %s; %s" % (
            step["step"], fault, evidence(self.robot.monitor, annotations)), "Warning")
        self.go_on(fault, STEPS.index(step["step"]) + 1, annotations)

    def begin(self, fault, annotations):
        """A pipeline of its own for ``fault``."""
        self.record.begin()
        self.event("RepairStarted", "%s: %s" % (fault, evidence(self.robot.monitor, annotations)), "Warning")
        self.go_on(fault, self.first_step(fault), annotations)

    def go_on(self, fault, first, annotations):
        """The step that can help against ``fault``, from the ``first`` on, started, or why it waits."""
        self.record.blame(fault)
        self.now["next"] = self.helping(first, fault, annotations)
        if self.now["next"] != CALL and self.robot.desired.state != "ready":
            skipped = self.record.add_step(STEPS[self.now["next"]], "")
            skipped.update(ended_at=self.wall(), result="skipped: wanted %s" % self.robot.desired.state)
            self.now["next"] = CALL
        name = STEPS[self.now["next"]]
        refused = self.refused(name, annotations)
        if refused:
            self.now.update(phase="waiting", waiting=refused)
            return
        step = self.record.add_step(name, evidence(self.robot.monitor, annotations))
        self.now["waiting"] = ""
        if name == "call":
            self.call(step, annotations)
            return
        self.now.update(phase="acting", kind=self.now["kind"] or fault.kind)
        self.event("RepairStep", "%s for %s" % (name, fault), "Normal")
        threading.Thread(target=self.act, args=(step,), daemon=True).start()

    def call(self, step, annotations):
        step.update(ended_at=self.wall(), result="called")
        self.now["phase"] = "called"
        self.record.hold_silent(self.record.fault)
        self.name_parts(self.record.fault, annotations, self.broken_parts())
        self.event("RepairCalled",
                   "no step repairs it: someone is called to the robot: %s" % self.call_reason(), "Warning")

    def refused(self, name, annotations):
        """Why the step ``name`` may not run now, or ""."""
        if name == "call":
            return ""
        if name == "limit" and annotations.get(STATION_MARK):
            return "the Station is marked: the limit step moves the robot, and someone may be at it"
        return self.refusal() or self.outdated_check(annotations)

    def limit_step_due(self, annotations):
        """Whether a joint found past its limit under the call is moved back: once in a pipeline, on a robot wanted
        ready whose motors all answer. Not after a person took the call on (acknowledged): they may be at the robot."""
        if not self.robot.monitor.past_limit or any(step["step"] == "limit" for step in self.now["steps"]):
            return False
        if self.robot.desired.state != "ready" or self.record.driver_refusal():
            return False
        return not self.refused("limit", annotations)

    def outdated_check(self, annotations):
        """Why the self-check's failure is no cause for a step yet, or ""."""
        only_self_check = len(self.record.fault.causes) == 1 and self.record.fault.kinds <= {CHECK_FAILED, ROBOT_FAILED}
        if only_self_check and 0 < self_checked_at(annotations) <= self.refused_at:
            return "the self-check runs again: it failed while the robot was not to be touched"
        return ""

    def act(self, step):
        """One step of the driver and motors; the convergence and the socket's buttons wait meanwhile (repairing)."""
        robot = self.robot
        robot.repairing = step["step"]
        robot.mirror()  # taken from the Run that holds the robot
        with robot.lock:  # a press or a convergence step under way ends first
            pass
        try:
            robot.release(self.sleep)
            result = self.perform(step)
        except Exception as error:  # the vendor's service, or a step that did not take: recorded, and judged as any
            result = "failed: %s" % error
        finally:
            robot.repairing = ""
            robot.mirror()
            robot.changed.set()
        step.update(ended_at=self.wall(), result=result)
        self.now["phase"] = "verifying"
        self.record.save()

    def perform(self, step):
        """What ``step`` does to the driver and motors, and its result."""
        robot = self.robot
        if step["step"] == "limit":
            limit_step.bring_back(robot, self.pose, self.sleep)
            return "done"
        if step["step"] == "reboot":
            # The x86 goes down with this service; the next one verifies, and the convergence brings it up.
            robot.lower(True, self.sleep)
            robot.send("restart")
            step["result"] = "reboot asked"
            self.record.save()
            # Kept down until then: motors powered up meanwhile would be cut under a robot coming up.
            self.sleep(REBOOT_SECONDS)
            return "reboot asked"
        robot.lower(step["step"] == "power", self.sleep)
        robot.bring_up(self.sleep)
        self.restart_cameras()
        return "done"

    def end(self):
        """The fault is gone."""
        if self.now["steps"]:
            repaired_by = self.now["steps"][-1]["step"]
            # A fault gone while the site was called (one that comes and goes) is no repair: the same one is called
            # again at once, not cycled anew by the steps that did not repair it, until a day after they were last
            # tried.
            if self.now["kind"]:
                self.record.tried[self.now["kind"]] = (STEPS.index(repaired_by), self.wall())
            self.event("Repaired", "after %s: %s" % (repaired_by, self.now["cause"]), "Normal")
        self.record.end()

    def add_to_call(self, fault, annotations):
        """What is found under the call named in it, and people told of a motor or joint new in it."""
        self.record.hold_silent(fault)
        parts = self.broken_parts()
        new = [part for part in parts if part not in self.now["part"]]
        self.name_parts(fault, annotations, parts)
        if not new:
            return
        # Also after the call was ended: the driver is held off for a part nobody was told of.
        if self.record.driver_refusal():
            self.now["phase"] = "called"
        self.event("RepairCalled", "found under the call: %s" % self.call_reason(), "Warning")

    def name_parts(self, fault, annotations, parts):
        """What the person called is to look at, with what is found since: the stuck cameras and the broken
        ``parts``."""
        self.record.blame(fault or hardware_fault(self.record.held_silent()) or self.record.fault)
        self.now["part"] = "；".join(camera_parts(annotations) + parts) or self.now["part"]

    def broken_parts(self):
        """The silent motors, also while one answers again, and the joints past their limits, in words."""
        return [motor_of(code) for code in self.record.held_silent()] + [
            PAST_LIMIT_PART % joint_name(arm, joint) for arm, joint, _ in self.robot.monitor.past_limit]

    def calling(self):
        return self.now["phase"] == "called"

    def call_reason(self):
        return "；".join(filter(None, (self.now["part"], self.now["cause"])))

    def acknowledge(self):
        """A person ended the call at RLark (the call button pressed off): quiet from now on, the fault still marked
        (acknowledged) until it is gone; a fault after it calls again."""
        if not self.calling():
            return
        self.now["phase"] = "acknowledged"
        self.event("RepairCallAcknowledged",
                   "the call was ended at RLark; the fault stays marked: %s" % self.now["cause"], "Normal")
        self.record.save()
