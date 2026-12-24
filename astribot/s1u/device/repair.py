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
acknowledged), an Event for each step, and every pipeline that ended a line of the host's log (the last HISTORY_LINES).
"""
import json
import threading
import time

import kube
import limit_step
from camera_reasons import BEYOND_DRIVER, HANDS
from fault import (CAMERAS_DARK, CHECK_FAILED, CONTROL_GONE, DRIVER_DOWN, DRIVER_FELL, HARDWARE, ROBOT_FAILED, Fault,
                   all_stuck_for, camera_parts, fault_in, fault_of, hardware_fault, noted, self_checked_at)
from motors import joint_name, motor_of

STEPS = ("limit", "driver", "power", "reboot", "call")
LIMIT, DRIVER, POWER, REBOOT, CALL = range(len(STEPS))
FAULT_PERSIST_SECONDS = 15.0  # hardware and self-check faults must stay this long: a blip is none
MIN_VERIFY_SECONDS = 45.0  # a camera driver restart blanks the cameras for about 25 s
VERIFY_SECONDS = 420.0  # covers the cameras' HEALTHY_SECONDS until they count as back, and the self-check after it
REBOOT_VERIFY_SECONDS = 480.0  # the Orin and the x86 boot, the cameras' first 90 s, the first powered self-check
REBOOT_SECONDS = 300.0  # the vendor restarts the Orin, then the x86, within this long of its answer
REPEAT_SECONDS, REPEAT_CALLED_SECONDS = 1800.0, 86400.0
CLEAR_SECONDS = 300.0  # a call ends after this long without a fault: a silent motor or a bad link answers now and then
HISTORY_LINES, HISTORY_BRIEF = 200, 5
EVIDENCE_CHARACTERS = 1200
STATE, ANNOTATION = "rlark.io/repair-state", "rlark.io/repair"
STATION_MARK = "rlark.io/station-mark-set"  # a person marked the Station for repair or disabled it, and may be at the robot
PAST_LIMIT_PART = "%s停在限位以外，驱动起不来：用手移回限位内，或人离开后解除 Station 的标记，由修复流程移回"
CALLED = ("called", "acknowledged")
PRIVATE = ("next", "kind", "silent", "silent_label")  # of the record, not on the Node


def evidence(power, annotations):
    """What the robot shows now, for the record of a step: the cameras that are not ok, the self-check's failures,
    the vendor's error codes."""
    found = dict(cameras={view: {key: camera.get(key) for key in ("state", "last_result", "diagnosis")}
                          for view, camera in noted(annotations, "rlark.io/cameras").get("cameras", {}).items()
                          if camera.get("state") != "ok"},
                 self_check=noted(annotations, "rlark.io/self-check").get("failed", []),
                 errors=power.monitor.state()["errors"])
    text = json.dumps({key: value for key, value in found.items() if value}, ensure_ascii=False)
    return text[:EVIDENCE_CHARACTERS]


class Repair:
    """``power``: power.Power; ``restart_cameras()`` restarts the vendor's camera driver; ``event(reason, message,
    kind)`` tells the Node; ``record``: the host's file of the pipeline under way; ``log``: the host's file of the
    pipelines that ended; ``refusal()``: why the robot may not be touched now, or ""."""

    def __init__(self, power, restart_cameras, event, refusal, record, log, wall=time.time, sleep=time.sleep):
        self.power, self.restart_cameras, self.event, self.refusal = power, restart_cameras, event, refusal
        self.record, self.log, self.wall, self.sleep = record, log, wall, sleep
        self.fault_since = self.clear_since = None
        self.refused_at = 0.0  # when the robot was last not to be touched, or not wanted ready
        self.now = dict(phase="idle", cause="", steps=[], waiting="", started_at=None, history=[], part="",
                        next=DRIVER,  # the step to run, of STEPS
                        kind="",  # of fault.KINDS: the fault its first step was for, "" while no step ran
                        silent=[], silent_label=None)  # the motors found silent under the call, the desired state's label then
        # {kind: (index, at)}: the last step of the last pipeline that ran any for that kind, and when it ended. Of each
        # kind, since one bad camera is a stuck camera and a failed self-check by turns.
        self.tried = {}
        self.fault = Fault()  # the one under repair, whose text is the record's cause
        self.saving = threading.Lock()  # the step's thread writes too
        if record.exists():
            kept = json.loads(record.read_text())
            self.now.update(kept["now"])
            self.tried = kept.get("tried", {})  # an image before the steps tried were kept wrote none
            self.fault = fault_in(kept)
            if self.now["phase"] == "acting":  # this service restarted under a step: judged as any
                step = self.now["steps"][-1]
                step.update(ended_at=self.wall(), result=step["result"] or "the power service restarted during it")
                self.now["phase"] = "verifying"
        limit_step.put_back()  # a limit step this service was stopped under

    def save(self):
        with self.saving:
            kube.replace(str(self.record), json.dumps(dict(now=self.now, tried=self.tried, fault=vars(self.fault)),
                                                      ensure_ascii=False))

    def blame(self, fault):
        """``fault`` is what is repaired from now on."""
        self.fault, self.now["cause"] = fault, str(fault)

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
        return self.power.desired.state == "ready" and not self.power.monitor.state()["driver"]

    def cleared(self, fault, labels):
        """Whether the robot has shown no ``fault`` for CLEAR_SECONDS: while its monitor spoke, no camera was still on
        the way back and, after hardware errors, the driver ran, under which alone some of them show."""
        state, now = self.power.monitor.state(), self.wall()
        shows_under_driver = self.now["silent"] or HARDWARE in self.fault.kinds
        looked_at = (state["monitor"] and not self.driver_missing() and labels.get("rlark.io/camera-state") != "recovering"
                     and (state["driver"] or not shows_under_driver))
        clean = not fault and looked_at
        self.clear_since = (self.clear_since or now) if clean else None
        return clean and now - self.clear_since >= CLEAR_SECONDS

    def driver_refusal(self):
        """Why the driver stays off, or "": for a silent motor that someone is called to. Started again whenever the
        motor answers for a moment, it moves an arm on a joint that can drop out. The desired state set again at RLark
        says that it was repaired."""
        held = self.now["phase"] in CALLED and self.now["silent"] and self.now["silent_label"] == self.power.desired.label
        return "silent motor: set the desired state again after the repair" if held else ""

    def tick(self, labels, annotations):
        """One look; the steps themselves run on a thread of their own."""
        before = json.dumps(self.now)
        power = self.power
        seen = fault_of(power.monitor, power.pose.home, power.convergence.up, labels, annotations)
        self.advance(self.persisting(seen, labels), self.cleared(seen, labels), labels, annotations)
        if json.dumps(self.now) != before:
            self.save()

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
        if self.refusal() or self.power.desired.state != "ready":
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
        if self.power.monitor.past_limit:
            return LIMIT
        if fault.kind in self.tried:
            last, at = self.tried[fault.kind]
            if self.wall() - at < (REPEAT_CALLED_SECONDS if last == CALL else REPEAT_SECONDS):
                return last + 1
        return DRIVER

    def helping(self, first, fault, annotations):
        """The index of the first step, from the ``first`` on, that can help against ``fault``."""
        if fault.silent_motors:  # also before the limit step: no movement on a joint that can drop out
            return CALL
        if fault.only_cameras and all_stuck_for(annotations, HANDS):
            return CALL
        useless = set()
        if not self.power.monitor.past_limit:  # the joint was moved back by hand
            useless.add(LIMIT)
        if fault.kinds == {DRIVER_DOWN}:
            useless.add(DRIVER)
        if fault.only_cameras:
            # The motors' power is not the cameras': cutting it brings none back, and sinks the arms, at times past a
            # limit.
            useless.add(POWER)
        beyond_driver = all_stuck_for(annotations, BEYOND_DRIVER) or fault.kinds == {CONTROL_GONE}
        if beyond_driver and fault.kinds.isdisjoint((HARDWARE, ROBOT_FAILED)):
            # Stopping the driver and the motors takes the cameras that work away and brings back nothing beyond them.
            useless.update((DRIVER, POWER))
        return next((step for step in range(first, CALL) if step not in useless), CALL)

    def judge(self, fault, labels, annotations):
        """The last step's effect, once it can be told (settled): the robot repaired, or the next step."""
        step = self.now["steps"][-1]
        if not (fault.silent_motors or self.settled(labels, annotations, step)):
            return
        # Cameras still on their own ladder when the time is up have not come back: no repair.
        if not fault and labels.get("rlark.io/camera-state") == "recovering":
            fault = CAMERAS_DARK
        if not fault and not self.power.monitor.state()["driver"]:
            if self.wall() - self.refused_at < VERIFY_SECONDS:
                return  # not started while not to be touched or not wanted ready: it has its time from then on
            fault = DRIVER_FELL
        if not fault:
            return self.end()
        step["verdict"] = "fault remains: %s" % fault
        self.event("RepairStepFailed", "%s did not repair it: %s; %s" % (
            step["step"], fault, evidence(self.power, annotations)), "Warning")
        self.go_on(fault, STEPS.index(step["step"]) + 1, annotations)

    def begin(self, fault, annotations):
        """A pipeline of its own for ``fault``."""
        self.now.update(phase="waiting", steps=[], waiting="", started_at=self.wall(), part="", kind="",
                        silent=[], silent_label=None)
        self.event("RepairStarted", "%s: %s" % (fault, evidence(self.power, annotations)), "Warning")
        self.go_on(fault, self.first_step(fault), annotations)

    def go_on(self, fault, first, annotations):
        """The step that can help against ``fault``, from the ``first`` on, started, or why it waits."""
        self.blame(fault)
        self.now["next"] = self.helping(first, fault, annotations)
        if self.now["next"] != CALL and self.power.desired.state != "ready":
            self.now["steps"].append(dict(step=STEPS[self.now["next"]], at=self.wall(), ended_at=self.wall(),
                                          result="skipped: wanted %s" % self.power.desired.state, evidence=""))
            self.now["next"] = CALL
        name = STEPS[self.now["next"]]
        refused = self.refused(name, annotations)
        if refused:
            self.now.update(phase="waiting", waiting=refused)
            return
        step = dict(step=name, at=self.wall(), ended_at=None, result="", evidence=evidence(self.power, annotations))
        self.now["steps"].append(step)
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
        self.hold_silent(self.fault)
        self.name_parts(self.fault, annotations, self.broken_parts())
        self.event("RepairCalled", "no step repairs it: someone is called to the robot: %s" % self.call_reason(), "Warning")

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
        if not self.power.monitor.past_limit or any(step["step"] == "limit" for step in self.now["steps"]):
            return False
        return self.power.desired.state == "ready" and not self.driver_refusal() and not self.refused("limit", annotations)

    def outdated_check(self, annotations):
        """Why the self-check's failure is no cause for a step yet, or ""."""
        only_self_check = len(self.fault.causes) == 1 and self.fault.kinds <= {CHECK_FAILED, ROBOT_FAILED}
        if only_self_check and 0 < self_checked_at(annotations) <= self.refused_at:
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
            limit_step.bring_back(power, self.sleep)
            return "done"
        if step["step"] == "reboot":
            # The x86 goes down with this service; the next one verifies, and the convergence brings it up.
            power.lower(True, self.sleep)
            power.send("restart")
            step["result"] = "reboot asked"
            self.save()
            # Kept down until then: motors powered up meanwhile would be cut under a robot coming up.
            self.sleep(REBOOT_SECONDS)
            return "reboot asked"
        power.lower(step["step"] == "power", self.sleep)
        power.bring_up(self.sleep)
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
                self.tried[self.now["kind"]] = (STEPS.index(repaired_by), self.wall())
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

    def hold_silent(self, fault):
        """The driver held off (driver_refusal) for the silent motors of ``fault`` as well."""
        if fault.silent_motors:
            held = self.held_silent()
            self.now.update(silent=held + [code for code in fault.silent_motors if code not in held],
                            silent_label=self.power.desired.label)

    def held_silent(self):
        """The motors found silent under the call, until their driver may start."""
        return self.now["silent"] if self.driver_refusal() else []

    def add_to_call(self, fault, annotations):
        """What is found under the call named in it, and people told of a motor or joint new in it."""
        self.hold_silent(fault)
        parts = self.broken_parts()
        new = [part for part in parts if part not in self.now["part"]]
        self.name_parts(fault, annotations, parts)
        if not new:
            return
        if self.driver_refusal():  # also after the call was ended: the driver is held off for a part nobody was told of
            self.now["phase"] = "called"
        self.event("RepairCalled", "found under the call: %s" % self.call_reason(), "Warning")

    def name_parts(self, fault, annotations, parts):
        """What the person called is to look at, with what is found since: the stuck cameras and the broken
        ``parts``."""
        self.blame(fault or hardware_fault(self.held_silent()) or self.fault)
        self.now["part"] = "；".join(camera_parts(annotations) + parts) or self.now["part"]

    def broken_parts(self):
        """The silent motors, also while one answers again, and the joints past their limits, in words."""
        return [motor_of(code) for code in self.held_silent()] + [
            PAST_LIMIT_PART % joint_name(arm, joint) for arm, joint, _ in self.power.monitor.past_limit]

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
        self.save()

    def report(self):
        return {key: value for key, value in self.now.items() if key not in PRIVATE}
