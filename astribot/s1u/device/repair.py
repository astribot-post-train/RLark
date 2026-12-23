"""The robot's repair pipeline, run inside the power service, which holds the driver and the motors: what the cameras'
ladder (cameras.py) and the power convergence (power.py) did not bring back is repaired step by step, each step
recorded with what the robot showed at it, and the site called once no step helped; the whole description is
astribot/docs/s1u-robot.md.

A fault (fault): a stuck camera, a failed self-check, the vendor's error codes, its control process gone while the
robot is wanted home, a driver that does not stay up, or a joint past its limit. The STEPS, each tried once, from the
driver step: limit, driver, power, reboot, call; the ones that cannot help against the cause are passed over (helping).
The same kind of fault (KINDS) back within REPEAT_SECONDS goes on after the step that last repaired it; back within
REPEAT_CALLED_SECONDS of a pipeline whose steps ended in a call, it is called at once. After each step the fault is
judged again once the cameras and the self-check had their time (settled). A call names the parts (name_parts) and ends
once the robot showed no fault for CLEAR_SECONDS (cleared); a joint found past its limit under a call is still moved
back. The robot is touched only while no maintenance holds it and its emergency stop
is not pressed; a Run that holds it is taken from it meanwhile. A robot not wanted ready calls at once. What happened
is the Node's annotation rlark.io/repair and label rlark.io/repair-state (idle | acting | verifying | waiting |
repaired | called | acknowledged), an Event for each step, and every pipeline that ended a line of the host's log (the
last HISTORY_LINES).
"""
import functools
import json
import math
import re
import threading
import time
from pathlib import Path

import yaml

import kube
from camera_recovery import MISWIRED, NO_DEVICE, NO_SERVICE, UNANSWERING

STEPS = ("limit", "driver", "power", "reboot", "call")
VENDOR_CONFIG = Path("/vendor-config")  # the host's /etc/astribot_config/controller_config_s1
MOTOR_MAP = Path("/motor-config/motor_parameter_s1_u_v2.yaml")  # which motor is which on the boards, alike in every version
# The vendor's file as it was while the limit step has it widened; a second arm's is limit-kept1.json beside it.
LIMIT_KEPT = Path("/state/limit-kept.json")
LIMIT_SLACK = 0.1  # rad past where the joint stands: the driver's own check lets it be some 0.03 past its limit
HOME_SECONDS = 60.0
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
# How the cameras' ladder begins its reason for a camera off the Orin's USB and for the Orin's vendor service away:
# neither the robot's driver nor its motors bring such a camera back.
BEYOND_DRIVER = tuple(reason.split("（")[0] for reason in (NO_DEVICE, NO_SERVICE))
# And for one that only hands bring back: another plug, cable or camera.
HANDS = tuple(reason.split("%")[0] for reason in (MISWIRED, UNANSWERING))
CAMERA_FAULTS = {"camera stuck", "cameras still without frames", "self-check failed"}
CAMERA_ITEM = "相机 "  # how the self-check names its item of a camera
# The code of a motor that does not answer its EtherCAT board: the board, and the motor's place among the board's in
# the vendor's motor map (no CAN port, nor CAN id). It comes and goes by itself, and no step here changes that.
MOTOR_SILENT = re.compile(r"122([123])0([0-8])00")
MOTORS = {"astribot_arm_left": "左臂第 %d 关节", "astribot_arm_right": "右臂第 %d 关节", "astribot_torso": "躯干第 %d 关节",
          "astribot_head": "头部第 %d 关节", "astribot_chassis": "底盘第 %d 个轮子", "astribot_gripper_left_v1": "左夹爪",
          "astribot_gripper_right_v1": "右夹爪"}
PAST_LIMIT = "%s停在限位以外，驱动起不来：用手移回限位内，或人离开后解除 Station 的标记，由修复流程移回"
CALLED = ("called", "acknowledged")
# The vendor's control process (power.CONTROL_PORT), which every movement goes through, not answering while the robot is
# wanted home: a restart of the driver does not bring it back, the vendor's restart of the robot does.
CONTROL_GONE = "the vendor's control process does not answer"
DRIVER_DOWN = "the driver does not stay up"
DRIVER_ATTEMPTS = 3
# The self-check failed on more than cameras, and on what: the driver serves no joints, say.
ROBOT_FAILED = "self-check failed: "
# What makes a fault the same one again: its cause also names codes and positions, and the failures that came with it.
KINDS = ("past its limit", ROBOT_FAILED, "camera", "hardware errors", CONTROL_GONE, DRIVER_DOWN, "self-check failed")


def noted(annotations, name):
    """The JSON object of the Node's annotation ``name``, empty before it was first written."""
    return json.loads(annotations.get(name, "{}"))


def failing_cameras(annotations):
    return {view: camera for view, camera in noted(annotations, "rlark.io/cameras").get("cameras", {}).items()
            if camera.get("state") != "ok"}


def stuck_cameras(annotations):
    """{view: camera} of the cameras the ladder gave up, also one that sends for a moment."""
    return {view: camera for view, camera in noted(annotations, "rlark.io/cameras").get("cameras", {}).items()
            if camera.get("step") == 3}


def all_stuck_for(annotations, reasons):
    """Whether the reason of every camera the ladder gave up begins with one of ``reasons``."""
    stuck = stuck_cameras(annotations).values()
    return bool(stuck) and all((camera.get("last_result") or "").startswith(reasons) for camera in stuck)


def kind_of(cause):
    return next(kind for kind in KINDS if kind in cause)


def silent_motors(cause):
    """The vendor's error codes in the fault ``cause`` when each is of a silent motor, else none."""
    found = re.search(r"hardware errors ([\d,]+)", cause)
    codes = found[1].split(",") if found else []
    return codes if all(MOTOR_SILENT.fullmatch(code) for code in codes) else []


def joint_name(config, index):
    """The joint ``index`` (from 0, as the vendor counts) of the part with the vendor's controller ``config``, in words."""
    name = MOTORS.get(config, config + " 第 %d 关节")
    return name % (index + 1) if "%" in name else name


@functools.lru_cache(maxsize=None)
def motor_of(code):
    """The silent motor of the vendor's ``code`` in words, by the vendor's motor map and controller configs."""
    board, place = map(int, MOTOR_SILENT.fullmatch(code).groups())
    try:
        places = yaml.safe_load(MOTOR_MAP.read_text())["slave_id_to_motor_id"]
        motor = next(motor for motor, at in places.items() if at[:2] == [board - 1, place])
        for config in MOTORS:
            motors = yaml.safe_load((VENDOR_CONFIG / (config + ".yaml")).read_text())["motor_id_list"]
            if motor in motors:
                check = "先查夹爪一端的 48 V 和 CAN 插头" if "gripper" in config else "检查它的 48 V 和 CAN 插头"
                return "%s电机驱动板（电机 %d，板 %d）不应答：断电后%s，再换驱动板" % (
                    joint_name(config, motors.index(motor)), motor, board, check)
    except (OSError, StopIteration):  # not in the vendor's files: named by its place alone
        pass
    return "板 %d 上序号 %d 的电机不应答：断电后检查它的 48 V 和 CAN 插头，再换驱动板" % (board, place)


def camera_parts(annotations):
    """The stuck cameras and why, in words."""
    return ["%s：%s" % (view, "；".join(dict.fromkeys(filter(None, (camera.get("last_result"), camera.get("usb_advice"))))))
            for view, camera in stuck_cameras(annotations).items()]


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
    """The vendor's controller configs as they were before the limit step widened them, also after this service restarted
    under the step."""
    for record in LIMIT_KEPT.parent.glob(LIMIT_KEPT.stem + "*.json"):
        kept = json.loads(record.read_text())
        Path(kept["path"]).write_text(kept["text"])
        record.unlink()


def widen(path, joint, position):
    """The limit of ``joint`` in the vendor's controller config ``path`` moved LIMIT_SLACK past ``position``."""
    key = "joint_upper_position:\n" if position > 0 else "joint_lower_position:\n"
    head, rest = path.read_text().split(key, 1)
    lines = rest.split("\n")
    lines[joint] = re.sub(r"-?[\d.]+$", "%.3f" % (position + math.copysign(LIMIT_SLACK, position)), lines[joint])
    path.write_text(head + key + "\n".join(lines))


def bring_back(power, sleep):
    """The joints past their limits moved back (the limit step): the driver refuses to start with them there, and no
    restart or power cycle moves them."""
    paths = {VENDOR_CONFIG / ("%s.yaml" % arm) for arm, _, _ in power.past_limit}
    for number, path in enumerate(paths):
        record = LIMIT_KEPT.with_name("%s%s.json" % (LIMIT_KEPT.stem, number or ""))
        record.write_text(json.dumps(dict(path=str(path), text=path.read_text())))
    try:
        for arm, joint, position in power.past_limit:
            widen(VENDOR_CONFIG / ("%s.yaml" % arm), joint, position)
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
        self.fault_since = self.clear_since = None
        self.refused_at = 0.0  # when the robot was last not to be touched, or not wanted ready
        self.now = dict(phase="idle", cause="", steps=[], waiting="", started_at=None, history=[], part="",
                        kind="",  # of KINDS: the fault its first step was for, "" while no step ran
                        silent=[], silent_label=None)  # the motors found silent under the call, the desired state's label then
        # {kind: (index, at)}: the last step of the last pipeline that ran any for that kind, and when it ended. Of each
        # kind, since one bad camera is a stuck camera and a failed self-check by turns.
        self.tried = {}
        self.saving = threading.Lock()  # the step's thread writes too
        if record.exists():
            kept = json.loads(record.read_text())
            self.now.update(kept["now"])
            self.tried = kept.get("tried", {})
            if self.now["phase"] == "acting":  # this service restarted under a step: judged as any
                step = self.now["steps"][-1]
                step.update(ended_at=self.wall(), result=step["result"] or "the power service restarted during it")
                self.now["phase"] = "verifying"
        put_back()  # a limit step this service was stopped under

    def save(self):
        with self.saving:
            # last: read by the version before, which a rollback starts on this record.
            kube.replace(str(self.record), json.dumps(dict(now=self.now, last=None, tried=self.tried), ensure_ascii=False))

    def fault(self, labels, annotations):
        """Why the robot needs repair now, or ""."""
        causes = []
        camera = labels.get("rlark.io/camera-state")
        if camera == "stuck":
            causes.append("camera stuck")
        if labels.get("rlark.io/self-check-state") == "failed":
            # A camera on its own ladder, or given up by it, accounts for the self-check's cameras and nothing else. The
            # round without motor power fails on the vendor's software while a robot boots, its cameras still to come.
            check = noted(annotations, "rlark.io/self-check")
            names = [item["name"] for item in check.get("failed", [])]
            others = [name for name in names if not name.startswith(CAMERA_ITEM)]
            if others and check["round"] == "powered":
                causes.append(ROBOT_FAILED + "、".join(others))
            elif camera != "recovering":
                causes.append("self-check failed")
        if self.power.summary() == "fault":
            causes.append("hardware errors %s" % ",".join(self.power.state()["errors"]))
        if self.power.pose.waiting == "control_unknown":
            causes.append(CONTROL_GONE)
        if self.power.tried == "driver_on" and self.power.attempts >= DRIVER_ATTEMPTS:
            causes.append(DRIVER_DOWN)
        causes += ["%s joint %d at %.3f is past its limit" % joint for joint in self.power.past_limit]
        return "; ".join(causes)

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
        return self.power.desired == "ready" and not self.power.state()["driver"]

    def cleared(self, fault, labels):
        """Whether the robot has shown no ``fault`` for CLEAR_SECONDS: while its monitor spoke, no camera was still on
        the way back and, after hardware errors, the driver ran, under which alone some of them show."""
        state, now = self.power.state(), self.wall()
        clean = (not fault and state["monitor"] and not self.driver_missing()
                 and labels.get("rlark.io/camera-state") != "recovering"
                 and (state["driver"] or not (self.now["silent"] or "hardware errors" in self.now["cause"])))
        self.clear_since = (self.clear_since or now) if clean else None
        return clean and now - self.clear_since >= CLEAR_SECONDS

    def driver_refusal(self):
        """Why the driver stays off, or "": for a silent motor that someone is called to. Started again whenever the
        motor answers for a moment, it moves an arm on a joint that can drop out. The desired state set again at RLark
        says that it was repaired."""
        held = self.now["phase"] in CALLED and self.now["silent"] and self.now["silent_label"] == self.power.label
        return "silent motor: set the desired state again after the repair" if held else ""

    def tick(self, labels, annotations):
        """One look; the steps themselves run on a thread of their own."""
        before = json.dumps(self.now)
        fault, phase = self.fault(labels, annotations), self.now["phase"]
        cause, cleared = self.persisting(fault, labels), self.cleared(fault, labels)
        if phase in ("idle", "repaired") and cause:
            self.begin(cause, self.first_step(cause, annotations), annotations)
        elif phase == "waiting" and cause:
            self.now.update(cause=cause, next=self.helping(self.now["next"], cause, annotations))
            self.next(annotations)
        elif phase == "verifying":
            self.judge(cause, labels, annotations)
        elif phase in ("waiting", *CALLED) and cleared:
            self.end()
        elif self.power.past_limit and self.limit_allowed(cause, annotations):
            self.begin(cause, self.first_step(cause, annotations), annotations)
        if self.now["phase"] in CALLED and self.name_parts(cause, annotations):
            if self.driver_refusal():  # also after the call was ended: the driver is held off for a part nobody was told of
                self.now["phase"] = "called"
            self.event("RepairCalled", "found under the call: %s" % self.call_reason(), "Warning")
        if json.dumps(self.now) != before:
            self.save()

    def persisting(self, cause, labels):
        """The fault's ``cause`` once it stayed FAULT_PERSIST_SECONDS, at once for a camera its ladder gave up and for a
        silent motor, which may answer again before that and drop out under the driver started on it; else ""."""
        now = self.wall()
        if self.refusal() or self.power.desired != "ready":
            self.refused_at = now
        if not cause:
            self.fault_since = None
            return ""
        if labels.get("rlark.io/camera-state") == "stuck" or silent_motors(cause):
            return cause
        if self.fault_since is None:
            self.fault_since = now
        return cause if now - self.fault_since >= FAULT_PERSIST_SECONDS else ""

    def first_step(self, cause, annotations):
        """The index of the step a pipeline for ``cause`` begins with."""
        if self.power.past_limit:
            return self.helping(STEPS.index("limit"), cause, annotations)
        first = STEPS.index("driver")
        if kind_of(cause) in self.tried:
            last, at = self.tried[kind_of(cause)]
            if self.wall() - at < (REPEAT_CALLED_SECONDS if STEPS[last] == "call" else REPEAT_SECONDS):
                first = last + 1
        return self.helping(first, cause, annotations)

    def helping(self, first, cause, annotations):
        """The index of the first step, from the ``first`` on, that can help against ``cause``."""
        only_cameras = cause.startswith("camera") and CAMERA_FAULTS.issuperset(cause.split("; "))
        # Also before the limit step: no movement on a joint that can drop out.
        if silent_motors(cause) or only_cameras and all_stuck_for(annotations, HANDS):
            return STEPS.index("call")
        if first == STEPS.index("limit") and self.power.past_limit:
            return first
        first = max(first, STEPS.index("driver"))  # the joint was moved back by hand while the limit step waited
        if cause == DRIVER_DOWN:
            first = max(first, STEPS.index("power"))
        # The motors' power is not the cameras': cutting it brings none back, and sinks the arms, at times past a limit.
        if only_cameras and first == STEPS.index("power"):
            first = STEPS.index("reboot")
        # Stopping the driver and the motors takes the cameras that work away and brings no such camera back: the
        # reboot at once.
        for_driver = "hardware errors" in cause or ROBOT_FAILED in cause
        if not for_driver and (all_stuck_for(annotations, BEYOND_DRIVER) or cause == CONTROL_GONE):
            first = max(first, STEPS.index("reboot"))
        return min(first, STEPS.index("call"))

    def judge(self, cause, labels, annotations):
        """The last step's effect, once it can be told (settled): the robot repaired, or the next step."""
        step = self.now["steps"][-1]
        if not (silent_motors(cause) or self.settled(labels, annotations, step)):
            return
        # Cameras still on their own ladder when the time is up have not come back: no repair.
        if not cause and labels.get("rlark.io/camera-state") == "recovering":
            cause = "cameras still without frames"
        if not cause and not self.power.state()["driver"]:
            if self.wall() - self.refused_at < VERIFY_SECONDS:
                return  # not started while not to be touched or not wanted ready: it has its time from then on
            cause = DRIVER_DOWN
        if not cause:
            return self.end()
        step["verdict"] = "fault remains: %s" % cause
        self.event("RepairStepFailed", "%s did not repair it: %s; %s" % (
            step["step"], cause, evidence(self.power, annotations)), "Warning")
        self.now.update(cause=cause, next=self.helping(STEPS.index(step["step"]) + 1, cause, annotations))
        self.next(annotations)

    def begin(self, cause, first, annotations):
        self.now.update(phase="waiting", cause=cause, steps=[], waiting="", started_at=self.wall(), next=first, part="",
                        kind="", silent=[], silent_label=None)
        self.event("RepairStarted", "%s: %s" % (cause, evidence(self.power, annotations)), "Warning")
        self.next(annotations)

    def next(self, annotations):
        """The next step started, or why it waits."""
        name = STEPS[self.now["next"]]
        if name != "call" and self.power.desired != "ready":
            self.now["steps"].append(dict(step=name, at=self.wall(), ended_at=self.wall(),
                                          result="skipped: wanted %s" % self.power.desired, evidence=""))
            self.now["next"], name = STEPS.index("call"), "call"
        refused = self.refused(name, annotations)
        if refused:
            self.now.update(phase="waiting", waiting=refused)
            return
        step = dict(step=name, at=self.wall(), ended_at=None, result="", evidence=evidence(self.power, annotations))
        self.now["steps"].append(step)
        self.now.update(waiting="")
        if name == "call":
            step.update(ended_at=self.wall(), result="called")
            self.now["phase"] = "called"
            self.name_parts(self.now["cause"], annotations)
            self.event("RepairCalled", "no step repairs it: someone is called to the robot: %s" % self.call_reason(),
                       "Warning")
            return
        self.now.update(phase="acting", kind=self.now["kind"] or kind_of(self.now["cause"]))
        self.event("RepairStep", "%s for %s" % (name, self.now["cause"]), "Normal")
        threading.Thread(target=self.act, args=(step,), daemon=True).start()

    def refused(self, name, annotations):
        """Why the step ``name`` may not run now, or ""."""
        if name == "call":
            return ""
        if name == "limit" and annotations.get(STATION_MARK):
            return "the Station is marked: the limit step moves the robot, and someone may be at it"
        return self.refusal() or self.outdated_check(annotations)

    def limit_allowed(self, cause, annotations):
        """Whether the limit step may run out of a call: once in a pipeline, on a robot wanted ready whose motors all
        answer, and not after a person took the call on (acknowledged): they may be at the robot."""
        return bool(cause) and self.calling() and self.power.desired == "ready" and not (
            self.driver_refusal() or self.refused("limit", annotations)
            or "limit" in [step["step"] for step in self.now["steps"]])

    def outdated_check(self, annotations):
        """Why the self-check's failure is no cause for a step yet, or ""."""
        only_self_check = self.now["cause"].startswith("self-check failed") and "; " not in self.now["cause"]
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
            # A fault gone while the site was called (one that comes and goes) is no repair: the same one is called again
            # at once, not cycled anew by the steps that did not repair it, until a day after they were last tried.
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

    def name_parts(self, cause, annotations):
        """What the person called is to look at, with what is found since: the stuck cameras, the joints past their limits,
        the silent motors, also while one answers again, until its driver may start. The motors and joints new in it."""
        silent, held = silent_motors(cause), self.now["silent"] if self.driver_refusal() else []
        if silent:
            held = held + [code for code in silent if code not in held]
            self.now.update(silent=held, silent_label=self.power.label)
        self.now["cause"] = cause or (held and "hardware errors %s" % ",".join(held)) or self.now["cause"]
        parts = [motor_of(code) for code in held]
        parts += [PAST_LIMIT % joint_name(arm, joint) for arm, joint, _ in self.power.past_limit]
        new = [part for part in parts if part not in self.now["part"]]
        self.now["part"] = "；".join(camera_parts(annotations) + parts) or self.now["part"]
        return new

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
        self.event("RepairCallAcknowledged", "the call was ended at RLark; the fault stays marked: %s" % self.now["cause"], "Normal")
        self.save()

    def report(self):
        return {key: value for key, value in self.now.items() if key not in ("next", "kind", "silent", "silent_label")}
