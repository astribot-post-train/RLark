"""What an S1U is now: the status codes its vendor's system monitor publishes (30 Hz: module 12 power, 13 driver; level
0 normal, 1 warning, 2 error; WARNINGS are no fault), the hardware's own codes and the end of the driver's process read
into one state (robot_state) and one word (Monitor.summary), and the vendor page's conditions on it (refusal)."""
import re
import time
from math import ceil
from pathlib import Path

EMERGENCY_STOP, DRIVER_NORMAL = "12200100", "13000000"
# Of level 2 but not in the vendor's error map, with the robot working under it for hours: counted as an error it
# had robots repaired that were fine.
WARNINGS = {"12260000"}
POWER_OFF_SECONDS = 10.0  # the vendor's page: "关节电机下电后需等待10s后方可上电"
# A fault is an error code held this long: the driver's 12260000 comes for under a second every 30 s on a robot that
# works.
FAULT_SECONDS = 3.0
CODES_SECONDS = 0.5  # the vendor's monitor publishes at 30 Hz
# The hardware's code stays in the monitor's publications for 0.8 s after the motors went off: without a report of
# its own during this many publications (counted, not timed: a stall of this process is no loss of power) they are off.
MOTORS_PUBLICATIONS = 9
DRIVER_LOG = Path("/driver-log")  # the host's /opt/astribot_ros/log/astribot_driver: a file per start in error/
PAST_LIMIT = re.compile(r"(astribot_\w+) joint (\d+) (-?[\d.]+) -?[\d.]+ joint encoder position out of limit")
# The end of the driver: its codes stay in the monitor's publications for 0.8 s after it, and the hardware's code
# counts as reported after it once it is this much younger (the code's own period is 33 ms).
GONE_SECONDS, HEALTH_SECONDS = 1.0, 0.1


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
        return dict(monitor=False, powered=False, driver=False, emergency_stop=False, ready=False, errors=[],
                    warnings=[], power_level=None, driver_level=None, power_wait_s=0.0, driver_stop_wait_s=0.0)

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


def refusal(action, state):
    """Why ``action`` is not sent now, or "": the vendor page's conditions."""
    if not state["monitor"]:
        return "vendor_monitor_down"
    if action == "power_on" and state["power_wait_s"] > 0:
        return "power_off_wait"
    if action == "power_off" and state["driver"]:
        return "driver_running"  # the page asks to stop the driver first
    if action == "power_off" and state["driver_stop_wait_s"] > 0:
        return "driver_stop_wait"  # the arms are still sinking
    if action == "driver_on" and state["power_level"] not in (0, 1):
        return "not_powered"
    return ""


def unusable(state):
    """Why RLark does nothing with a robot in ``state``, in words, or ""."""
    if not state["monitor"]:
        return "the vendor's system monitor does not answer"
    return "emergency stop" if state["emergency_stop"] else ""


class NotReached(RuntimeError):
    """The robot was not lowered or brought up: ``status`` and ``body`` are the socket's answer, a step refused (409,
    its reason) or one whose effect did not show in time (504)."""

    def __init__(self, status, why, state):
        super().__init__(why)
        self.status, self.body = status, {"reason" if status == 409 else "detail": why, "state": state}


class Monitor:
    """The vendor's codes as last published; ``changed`` is set when what the convergence goes by changed.
    ``driver_stop_seconds``: how long after the driver the motors keep their power."""

    def __init__(self, driver_stop_seconds, changed):
        self.driver_stop_seconds, self.changed = driver_stop_seconds, changed
        self.codes, self.codes_at, self.powered_off_at = [], -float("inf"), None
        # Since when the vendor's codes have held an error without a break: an emergency stop or a silent monitor is
        # one.
        self.errors_since = None
        self.last_errors = []  # the error codes of the last publication that had any: why a driver that fell did
        self.driver_at = self.gone_at = -float("inf")  # when the driver was last seen running, and its process to end
        self.hardware_at, self.unreported = None, 0  # the hardware's own last code, the publications since
        self.process = None  # the driver's process, while it lives
        self.past_limit = []  # (part, joint, position) of each joint the driver ended on: limit_step.py moves them back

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

    def within_limits(self):
        """The driver runs steadily: no joint is past its limit any more."""
        self.past_limit = []

    def state(self):
        fresh = time.monotonic() - self.codes_at < CODES_SECONDS
        off = None if self.powered_off_at is None else time.monotonic() - self.powered_off_at
        return robot_state(self.codes if fresh else None, off,
                           max(0.0, self.driver_stop_seconds - (time.monotonic() - self.driver_at)))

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
