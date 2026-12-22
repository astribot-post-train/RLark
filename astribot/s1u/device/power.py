"""The S1U's power and driver (the vendor control centre's 电源 / 启动 / 重启 without its page), for the power service
(power_service.py); the whole description is astribot/docs/s1u-robot.md.

The vendor's buttons are std_srvs/SetBool calls to its system monitor (SERVICES); its state is the monitor's status
codes (30 Hz: module 12 power, 13 driver; level 0 normal, 1 warning, 2 error; WARNINGS are no fault). The vendor's
services check nothing, so the page's refusals are here (refusal), and every way to off is the model's: the driver
stopped first, the motors off S1U_DRIVER_STOP_SECONDS after it, so that the arms sink.

On the Node (node_link.py): label rlark.io/robot-power is the desired state (off | powered | ready[.<when>]; none:
ready). converge brings the robot to its desired state whenever the Node, the codes or the driver's process change:
up always (each recovery recorded), down only when a person lowers it or a maintenance's lease (the node tuner's
/run/rlark/s1u/maintenance) holds it. A Run that uses the robot wants it ready until a person sets it again. RLark
waits for no Run: a lowering, a maintenance, a repair or a person's home press takes the robot from the Run that holds
it (its claim withheld from the device layer, mirror) and gives it back after. A restart the holding Run asks for
(rlark.io/robot-restart) runs once per id and holder (restart.py).
"""
import json
import re
import threading
import time
from math import ceil
from pathlib import Path

import host
import kube
from restart import Restart

SERVICES = {"power_on": ("power_command", True), "power_off": ("power_command", False),
            "driver_on": ("driver_command", True), "driver_off": ("driver_command", False),
            "restart": ("reboot_command", True)}
EMERGENCY_STOP, DRIVER_NORMAL = "12200100", "13000000"
# Of level 2 but not in the vendor's error map, with the robot working under it for hours: counted as an error it
# had robots repaired that were fine.
WARNINGS = {"12260000"}
POWER_OFF_SECONDS = 10.0  # the vendor's page: "关节电机下电后需等待10s后方可上电"
# A fault is an error code held this long: the driver's 12260000 comes for under a second every 30 s on a robot that works.
FAULT_SECONDS = 3.0
CODES_SECONDS = 0.5  # the vendor's monitor publishes at 30 Hz
# The hardware's code stays in the monitor's publications for 0.8 s after the motors went off: without a report of
# its own during this many publications (counted, not timed: a stall of this process is no loss of power) they are off.
MOTORS_PUBLICATIONS = 9
CLOCK_FILE = Path("/host/clock.json")  # the clock container's last measurement (clock/clock.py)
DRIVER_LOG = Path("/driver-log")  # the host's /opt/astribot_ros/log/astribot_driver: a file per start in error/
PAST_LIMIT = re.compile(r"(astribot_\w+) joint (\d+) (-?[\d.]+) -?[\d.]+ joint encoder position out of limit")
# A clock about to lock: the driver waits for it (at most CLOCK_WAIT_SECONDS), since once it runs the clock only slews.
CLOCK_SETTLING = (None, "slewing", "unreachable", "no_hardware_clock")
CLOCK_WAIT_SECONDS = 30.0
RAISES = ("power_on", "driver_on", "bring_up")
BRING_UP_SECONDS = 60.0
SHUT_DOWN_SECONDS = 30.0
DESIRED = ("off", "powered", "ready")
LOWERS = {"driver_off": "powered", "power_off": "off", "shut_down": "off", "restart": "off"}
RETRY_SECONDS, RETRY_LIMIT = dict(power_on=15.0, driver_on=10.0), 600.0  # the vendor takes 8 s and 3 s
STEADY_SECONDS = 20.0
DOWN_RETRY_SECONDS = 5.0  # a step down whose effect the codes do not show yet is asked for again after this
LOOK_SECONDS = 0.2  # between looks
# The end of the driver: its codes stay in the monitor's publications for 0.8 s after it, and the hardware's code
# counts as reported after it once it is this much younger (the code's own period is 33 ms).
GONE_SECONDS, HEALTH_SECONDS = 1.0, 0.1
# A movement that takes the robot from its Run waits this long for the device layer to release the Run's session (its
# chunk stops at the next control tick; the release stops and holds the robot and closes its capture).
RELEASE_SECONDS = 15.0
CLAIM = "rlark.io/robot-claim"


def reports(codes, module):
    """Whether ``codes`` holds a code of the vendor's ``module`` ("12" power, "13" driver)."""
    return any(code.startswith(module) for code in codes)


def errors_of(codes):
    return [code for code in codes if code[2] == "2" and code not in WARNINGS]


def robot_state(codes, powered_off_s=None, driver_stop_wait_s=0.0):
    """The robot as the vendor's page reads it from the status ``codes`` (None: its monitor is not publishing).
    ``powered_off_s``: seconds since the motors were powered off (by this service's call, or seen off);
    ``driver_stop_wait_s``: seconds until the motors may be powered off after the driver that was running."""
    if codes is None:
        return dict(monitor=False, powered=False, driver=False, emergency_stop=False, ready=False, errors=[], warnings=[],
                    power_level=None, driver_level=None, power_wait_s=0.0, driver_stop_wait_s=0.0)

    def level(module):
        return max((int(code[2]) for code in codes if code.startswith(module)), default=None)

    def tenths(seconds):
        return ceil(seconds * 10) / 10  # never less than what is left

    wait = 0.0 if powered_off_s is None else max(0.0, POWER_OFF_SECONDS - powered_off_s)
    errors = sorted(errors_of(codes))
    return dict(monitor=True, powered=reports(codes, "12"), driver=reports(codes, "13"),
                emergency_stop=EMERGENCY_STOP in codes, ready=DRIVER_NORMAL in codes and not errors, errors=errors,
                warnings=sorted(WARNINGS.intersection(codes)), power_level=level("12"), driver_level=level("13"),
                power_wait_s=tenths(wait), driver_stop_wait_s=tenths(driver_stop_wait_s))


def refusal(action, state, force=False):
    """Why ``action`` is not sent now, or None: the vendor page's conditions."""
    if not state["monitor"]:
        return "vendor_monitor_down"
    if action == "power_on" and state["power_wait_s"] > 0:
        return "power_off_wait"
    if action == "power_off" and state["driver"] and not force:
        return "driver_running"  # the page asks to stop the driver first, and offers 强制下电
    if action == "power_off" and state["driver_stop_wait_s"] > 0:
        return "driver_stop_wait"  # the arms are still sinking
    if action == "driver_on" and state["power_level"] not in (0, 1):
        return "not_powered"
    return None


def raising_step(state, target):
    """The button that brings the robot a step up towards ``target``, or None once it is there."""
    if target != "off" and not state["powered"]:
        return "power_on"
    return "driver_on" if target == "ready" and not state["driver"] else None


def lowering_step(state, target):
    """The button that brings the robot a step down towards ``target``, or None once it is no higher."""
    if target != "ready" and state["driver"]:
        return "driver_off"
    return "power_off" if target == "off" and state["powered"] else None


class Power:
    """The vendor's status codes and its three services. ``call(service, value)`` answers (success, message);
    ``record`` keeps the desired state on the host; ``hardware_serves()``: whether the hardware's own service is there
    (the vendor's power_on before it, at a boot, is lost without a word). ``pose`` and ``repair`` are set before
    anything runs (power_service.py)."""

    def __init__(self, call, record, driver_stop_seconds, hardware_serves):
        self.call, self.hardware_serves = call, hardware_serves
        self.driver_stop_seconds = driver_stop_seconds  # how long after the driver the motors keep their power
        self.changed = threading.Event()  # something the convergence goes by changed (follow)
        self.lock = threading.Lock()  # one button at a time
        self.mirroring = threading.Lock()  # the claim file is written from the watch, the convergence and the pose
        self.node = {}  # the Node as last watched: {"labels", "annotations"}, empty until it was read (watch)
        self.pose = None  # its home movement (Pose), stopped before the robot is lowered or brought up for a Run
        self.repair, self.repairing = None, ""  # the pipeline (Repair) and its step under way: nothing else acts then
        self.restart = Restart(self, record.with_name("restarts.json"))
        # What the vendor's monitor and hardware say.
        self.codes, self.codes_at, self.powered_off_at = [], -float("inf"), None
        # Since when the vendor's codes have held an error without a break: an emergency stop or a silent monitor is one.
        self.errors_since = None
        self.last_errors = []  # the error codes of the last publication that had any: why a driver that fell did
        self.driver_at = self.gone_at = -float("inf")  # when the driver was last seen running, and its process to end
        self.hardware_at, self.unreported = None, 0  # the hardware's own last code, the publications since
        self.process = None  # the driver's process, while it lives
        self.past_limit = []  # (part, joint, position) of each joint the driver ended on: repair.py moves them back
        # Where the convergence is.
        self.waiting, self.recovered = "", []  # why nothing converges now; the recoveries
        self.leased = False  # a maintenance's lease lowers the robot: it is taken from its Run meanwhile
        self.tried, self.pause, self.retry_at, self.converged = None, 0.0, 0.0, False
        self.attempts = 0  # sends of self.tried that did not take: the repair pipeline takes over a driver that falls
        self.clock_wait_at = None  # since when driver_on waits for the clock
        self.steady_at, self.down = None, (None, 0.0)  # up since; the last step down, and when it may be sent again
        self.load(record)

    def load(self, record):
        """What is kept on the host for while the API server is away: the desired state, the one the robot was last
        lowered to, the label as last read (None: never read, the robot is left as it is), the label a Run used the
        robot under (wanted ready while it still reads that) and the Run a person lowered the robot under (yielded:
        kept from it until its desired state is set again or another Run holds it)."""
        self.record = record
        kept = json.loads(record.read_text()) if record.exists() else dict(
            desired="ready", applied="ready", label=None, used=None)
        self.desired, self.applied, self.label, self.used = kept["desired"], kept["applied"], kept["label"], kept["used"]
        self.yielded = kept.get("yielded")  # power.json written before yielded was persisted lacks it

    def keep(self, desired, applied):
        """The caller holds ``lock``."""
        self.desired, self.applied = desired, applied
        kube.replace(str(self.record), json.dumps(dict(
            desired=desired, applied=applied, label=self.label, used=self.used, yielded=self.yielded)) + "\n")

    def claim(self):
        """The Run that holds the robot by its Node as last watched, or None."""
        return self.node.get("labels", {}).get(CLAIM)

    def taken(self, holder):
        """Whether RLark takes the robot from the Run ``holder`` now: a person's home press, a lowering made while it
        held the robot, a maintenance that lowers it or a step of the repair pipeline."""
        return bool(holder) and (holder == self.yielded or self.leased or bool(self.repairing)
                                 or self.pose.taking)

    def mirror(self):
        """The claim of the Node as last watched into CLAIM_FILE for the device layer, withheld while RLark takes the
        robot: the device layer ends the Run's session within a control tick (its robot stopped and held, its control
        handed back) and admits none of it until the claim is back."""
        holder = self.claim()
        with self.mirroring:
            if holder and not self.taken(holder):
                kube.replace(str(host.CLAIM_FILE), json.dumps(dict(holder=holder)))
            else:
                host.CLAIM_FILE.unlink(missing_ok=True)

    def receive(self, text):
        """One publication of the status codes (comma-separated); those of a driver that just ended are not its."""
        now, before = time.monotonic(), self.codes
        self.unreported += 1
        gone = ()  # the modules whose codes are old ones
        if now - self.gone_at < GONE_SECONDS:
            gone += ("13",)
        if self.hardware_at is not None and self.unreported > MOTORS_PUBLICATIONS:
            gone += ("12",)
        self.codes, self.codes_at = [code for code in text.split(",") if code and not code.startswith(gone)], now
        if reports(self.codes, "13"):
            self.driver_at = now
        powering_off = self.powered_off_at is not None and now - self.powered_off_at < POWER_OFF_SECONDS
        if powering_off and reports(before, "12") and not reports(self.codes, "12"):
            # The vendor counts its 10 s from when the motors go off, a moment after our power_off returned: a
            # power_on sent 10 s after the call was ignored, and its retry came 15 s later.
            self.powered_off_at = now
        self.last_errors = errors_of(self.codes) or self.last_errors
        if sorted(self.codes) != sorted(before):
            self.changed.set()

    def hardware(self, codes):
        """One publication of the hardware's own codes: while it answers, the motors are on."""
        if reports(map(str, codes), "12"):
            self.hardware_at, self.unreported = time.monotonic(), 0
            if self.gone_at + HEALTH_SECONDS < self.hardware_at < self.gone_at + GONE_SECONDS:
                self.changed.set()

    def ended(self):
        """The driver's process ended: on the joints past their limits, when its start's error log says so."""
        self.process, self.driver_at, self.gone_at = None, time.monotonic(), time.monotonic()
        logs = sorted((DRIVER_LOG / "error").glob("log_error_*.log"), key=lambda path: path.stat().st_mtime)
        found = PAST_LIMIT.findall(logs[-1].read_text(errors="replace")) if logs else []
        last = {(part, int(joint)): float(position) for part, joint, position in found}  # logged more than once
        self.past_limit = [(*joint, position) for joint, position in last.items()]
        self.codes = [code for code in self.codes if not code.startswith("13")]
        self.changed.set()

    def state(self):
        fresh = time.monotonic() - self.codes_at < CODES_SECONDS
        off = None if self.powered_off_at is None else time.monotonic() - self.powered_off_at
        return robot_state(self.codes if fresh else None, off,
                           max(0.0, self.driver_stop_seconds - (time.monotonic() - self.driver_at)))

    def send(self, action):
        service, value = SERVICES[action]
        name = "/astribot_system_monitor/" + service
        if action in LOWERS:
            self.pose.halt(action)
            self.pose.lowering = True
        success, message = self.call(name, value)
        if action == "power_off":
            self.powered_off_at = time.monotonic()
        return dict(sent=name, value=value, success=success, message=message)

    def act(self, action, force=False, reason="", sleep=time.sleep):
        """(HTTP status, body) of one button on the socket. A press that lowers the robot below its desired state is
        refused: the desired state is lowered at RLark. A bring_up above it is a session's."""
        if force and not reason.strip():
            return 400, dict(detail="force needs a reason")
        if action in LOWERS and DESIRED.index(self.desired) > DESIRED.index(LOWERS[action]):
            return 409, dict(reason="desired", desired=self.desired, state=self.state())
        if action == "bring_up":
            refused = self.session_refusal()
            if refused:
                return 409, dict(reason=refused, state=self.state())
        with self.lock:
            return self.press(action, force, sleep)

    def session_refusal(self):
        """Why the device layer may not bring the robot up for a session, or "". The home movement is stopped: the Run
        marked the robot in use before this, so nothing starts after it."""
        if self.taken(self.claim()):
            # RLark takes the robot: a session admitted just before its claim was withheld does not bring it back up.
            return "taken"
        self.pose.halt("bring_up")
        return "roll_call_stop_unconfirmed" if self.pose.roll_call and self.pose.roll_call.active() else ""

    def busy_refusal(self, action):
        """Why ``action`` is not sent beside what RLark does with the robot now, or ""."""
        lease = host.maintenance()
        if self.repairing:
            return "repairing: %s" % self.repairing
        if self.restart.running():
            return "restarting"
        if action in RAISES and lease and lease["kind"]:
            return "maintenance: %s" % lease["why"]
        return self.repair.driver_refusal() if action in ("driver_on", "bring_up") else ""

    def press(self, action, force, sleep):
        """act's button, under the lock."""
        state = self.state()
        refused = self.busy_refusal(action)
        if refused:
            return 409, dict(reason=refused, state=state)
        if action in ("bring_up", "shut_down"):
            try:
                status, answer = self.bring_up(sleep) if action == "bring_up" else self.shut_down(sleep)
            except Exception as error:
                return 503, dict(detail="vendor service failed: %s" % error, state=self.state())
            if action == "bring_up" and status == 200:
                # A Run uses the robot: wanted ready from now on, until its desired state is set again at RLark.
                self.used = self.label
                self.keep("ready", "ready")
            return status, answer
        refused = refusal(action, state, force)
        if refused:
            return 409, dict(reason=refused, state=state)
        try:
            return 200, dict(self.send(action), state=self.state())
        except Exception as error:  # the service is gone or failed: the operator reads why
            return 503, dict(detail="vendor service failed: %s" % error, state=state)

    def wait(self, check, seconds, sleep):
        """Whether the monitor reports a state for which ``check(state)`` holds within ``seconds``. While it is silent
        the state reads powered and driver False, which says nothing about the robot."""
        until = time.monotonic() + seconds
        while True:
            state = self.state()
            if state["monitor"] and check(state):
                return True
            if time.monotonic() >= until:
                return False
            sleep(0.1)

    def release(self, sleep):
        """Waits up to RELEASE_SECONDS for the device layer to end the session of the Run the robot is taken from (its
        claim withheld). RLark's work goes on after that all the same: a session stuck being admitted would hold a
        robot whose driver cannot start, and the repair would wait for ever."""
        until = time.monotonic() + RELEASE_SECONDS
        while host.DEVICE_MARK in host.marks():
            if time.monotonic() >= until:
                print("%s the Run's session was not released within %d s: going on" % (
                    time.strftime("%F %T"), RELEASE_SECONDS), flush=True)
                return
            sleep(0.1)

    def lower(self, power_off, sleep):
        """The driver stopped and the arms let sink, then, when ``power_off``, the motors off; each step waited for up
        to SHUT_DOWN_SECONDS. What did not take, or "" (the vendor's service failing raises). A step is left out only
        when the monitor reports that it is not needed."""
        if not self.wait(lambda s: not s["driver"], 0, sleep):
            self.send("driver_off")
            if not self.wait(lambda s: not s["driver"], SHUT_DOWN_SECONDS, sleep):
                return "the driver is not reported stopped %d s after driver_off" % SHUT_DOWN_SECONDS
        if not self.wait(lambda s: s["driver_stop_wait_s"] == 0, SHUT_DOWN_SECONDS, sleep):
            return "the driver's stop has not settled"
        if power_off and not self.wait(lambda s: not s["powered"], 0, sleep):
            self.send("power_off")
            if not self.wait(lambda s: not s["powered"], SHUT_DOWN_SECONDS, sleep):
                return "the motors are not reported off %d s after power_off" % SHUT_DOWN_SECONDS
        return ""

    def shut_down(self, sleep):
        """The driver stopped and the motors off (lower), once the session of the Run the robot is taken from is
        released."""
        state = self.state()
        if not state["monitor"]:
            return 409, dict(reason="vendor_monitor_down", state=state)
        self.release(sleep)
        failed = self.lower(True, sleep)
        if failed:
            return 504, dict(detail=failed, state=self.state())
        return 200, dict(sent="shut_down", value=False, success=True, message="off", state=self.state())

    def bring_up(self, sleep):
        """Powered and the driver ready: power on unless powered (once the POWER_OFF_SECONDS since the motors went off
        are over), the driver once the motors are on, each step waited for up to BRING_UP_SECONDS."""
        def wait(check, seconds):
            return self.wait(check, seconds, sleep)

        wait(lambda s: s["power_wait_s"] == 0, POWER_OFF_SECONDS + 1.0)
        state = self.state()
        if not state["powered"]:
            refused = refusal("power_on", state)
            if refused:
                return 409, dict(reason=refused, state=state)
            self.send("power_on")
            if not wait(lambda s: s["powered"], BRING_UP_SECONDS):
                return 504, dict(detail="not powered within %d s" % BRING_UP_SECONDS, state=self.state())
        if not self.state()["driver"]:
            self.send("driver_on")
        if not wait(lambda s: s["ready"] or s["errors"], BRING_UP_SECONDS):
            return 504, dict(detail="not ready within %d s" % BRING_UP_SECONDS, state=self.state())
        state = self.state()
        if state["errors"]:
            return 504, dict(detail="errors: %s" % ",".join(state["errors"]), state=state)
        return 200, dict(sent="bring_up", value=True, success=True, message="ready", state=state)

    def summary(self):
        """What the robot is now, in a word (the Node's label STATE)."""
        state = self.state()
        if not state["errors"] or not state["monitor"] or state["emergency_stop"]:
            self.errors_since = None
        elif self.errors_since is None:
            self.errors_since = time.monotonic()
        if not state["monitor"]:
            return "unknown"
        if state["emergency_stop"]:
            return "estop"
        if self.errors_since is not None and time.monotonic() - self.errors_since >= FAULT_SECONDS:
            return "fault"
        if state["driver"]:
            return "ready"
        return "powered" if state["powered"] else "off"

    def converge(self, label, now, lease):
        """One step towards the desired state: that of ``label`` (the Node's label WANTED, "<state>" or
        "<state>.<when>"; anything else reads ready), or ready while the label is still the one a Run used the robot
        under; under a held ``lease`` (host.maintenance) the lower of it and the lease's. ``now`` is a monotonic time.
        At most one of the vendor's services is called; ``waiting`` says why none is. The caller holds ``lock``."""
        self.waiting = self.not_converging()
        if self.waiting:
            return
        desired = self.read_label(label)
        state = self.state()
        if not state["monitor"]:
            self.waiting = "the vendor's system monitor does not answer"
            return
        held = bool(lease and lease.get("held"))
        lowered = held and DESIRED.index(lease["power"]) < DESIRED.index(desired)
        if lowered != self.leased:
            self.leased = lowered
            self.mirror()
        target = lease["power"] if lowered else desired
        down = lowering_step(state, target)
        # A held lease lowers the robot also when it was lowered to its desired state before and started at the
        # vendor's page since: left alone, it would keep the maintenance waiting for good.
        if down and (target != self.applied or held):
            self.waiting = self.step_down(down, state, target, now, lease)
            return
        if target != self.applied:
            # What it comes back up from was asked for: bringing it up again is no recovery.
            self.keep(desired, target)
            self.converged = False
        self.waiting = self.step_up(state, target, now, lease)

    def not_converging(self):
        """What else has the robot, so that the convergence leaves it alone, or ""."""
        if self.restart.running():
            return "restart %s: %s" % (self.restart.now["id"], self.restart.now["phase"])
        return "repair: %s" % self.repairing if self.repairing else ""

    def read_label(self, label):
        """The desired state by ``label``, kept when it changed."""
        if label != self.used:
            self.used = None  # set again at RLark since the Run: the label's state is in force
        desired = label.split(".")[0]
        if self.used is not None or desired not in DESIRED:
            desired = "ready"
        if desired != self.desired or label != self.label:
            self.label = label
            self.yielded = self.claim() if desired != "ready" else None
            # A press lowers the robot to its state even if it was lowered to it before: it may have been started at
            # the vendor's page since. applied "ready" stands for "not lowered since the press" (ready lowers nothing).
            self.keep(desired, self.applied if desired == "ready" else "ready")
            self.mirror()
            self.tried, self.down = None, (None, 0.0)
        return desired

    def step_up(self, state, target, now, lease):
        """converge's step up towards ``target``: why none is sent, or ""."""
        if lease and lease["kind"]:
            return "maintenance: %s" % lease["why"]
        up = raising_step(state, target)
        if up is None:
            self.converged, self.clock_wait_at = True, None
            self.steady_at = now if self.steady_at is None else self.steady_at
            if now - self.steady_at >= STEADY_SECONDS:
                self.tried, self.past_limit = None, []
            return ""
        self.steady_at = None
        refused = self.up_refusal(up, state, now, lease)
        if refused:
            return refused
        if up != self.tried:  # the step before took: this one is a first attempt
            self.tried, self.pause, self.retry_at, self.attempts = up, RETRY_SECONDS[up], 0.0, 0
        if now < self.retry_at:
            # A driver that falls at once falls on the hardware's codes (a motor's undervoltage), only for a moment.
            fell_on = "; last error codes %s" % ",".join(self.last_errors) if self.last_errors else ""
            return "%s asked for; again %d s after it if it does not take%s" % (up, self.pause / 2, fell_on)
        was = self.summary()
        print("%s %s: the desired state is %s and the robot is %s" % (time.strftime("%F %T"), up, target, was), flush=True)
        if self.converged:  # it was as desired and fell from it: a recovery, for people to read
            self.recovered = (self.recovered + [dict(at=time.time(), action=up, was=was)])[-5:]
        self.send(up)
        self.retry_at, self.pause, self.attempts = now + self.pause, min(self.pause * 2, RETRY_LIMIT), self.attempts + 1
        return ""

    def step_down(self, down, state, target, now, lease):
        """Lowered by a person or for a maintenance, whatever marks the robot in use, once the device layer has
        released the Run's session (its claim withheld): the driver, then the motors."""
        if host.DEVICE_MARK in host.marks():
            return "%s waits for the device layer to release the Run's session" % down
        if down == "power_off" and state["driver_stop_wait_s"] > 0:
            return "power_off waits: the arms sink for %.0f s after the driver's stop" % self.driver_stop_seconds
        if down == self.down[0] and now < self.down[1]:
            return "%s: asked for" % down
        why = "maintenance: %s" % lease["why"] if self.leased else "the desired state is %s" % target
        print("%s %s: %s" % (time.strftime("%F %T"), down, why), flush=True)
        self.send(down)
        self.tried, self.down = None, (down, now + DOWN_RETRY_SECONDS)
        return ""

    def up_refusal(self, up, state, now, lease):
        """Why the step ``up`` is not sent now, or ""."""
        if lease is None:
            return "the node tuner has not said yet whether this boot needs a maintenance"
        if state["emergency_stop"]:
            return "emergency stop"
        if state["errors"]:
            return "errors %s" % ",".join(state["errors"])
        if refusal(up, state):
            return "the motors are not ready for %s yet" % up
        if up == "driver_on":
            return self.driver_on_refusal(now)
        return "" if self.hardware_serves() else "power_on: the vendor's hardware service is not there yet"

    def driver_on_refusal(self, now):
        """Why the driver is not started on motors that are ready, or ""; one that hangs is stopped first."""
        if self.repair.driver_refusal():
            return self.repair.driver_refusal()
        if self.process is not None:
            # It says nothing any more and its process lives on: the vendor starts no second one.
            if self.down[0] != "driver_off" or now >= self.down[1]:
                print("%s driver_off: the driver's process %d hangs" % (time.strftime("%F %T"), self.process), flush=True)
                self.down = ("driver_off", now + DOWN_RETRY_SECONDS)
                self.send("driver_off")
            return "driver_off: the driver's process hangs"
        if self.hardware_at is not None and self.hardware_at < self.gone_at + HEALTH_SECONDS:
            return "driver_on: the hardware has not reported since the driver's end"
        # The clock is jumped only while the driver is stopped: within a millisecond of the site's before the
        # driver starts (after a power cut above all), whoever holds the robot, rather than slewing under it.
        clocked = json.loads(CLOCK_FILE.read_text()).get("state") if CLOCK_FILE.exists() else None
        self.clock_wait_at = now if self.clock_wait_at is None else self.clock_wait_at
        if clocked in CLOCK_SETTLING and now - self.clock_wait_at < CLOCK_WAIT_SECONDS:
            return "driver_on waits for the clock to lock to the site's (%s)" % (clocked or "not measured")
        return ""
