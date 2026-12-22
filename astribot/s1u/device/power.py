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
(rlark.io/robot-restart) runs once per id and holder (restart_step).
"""
import contextlib
import fcntl
import json
import os
import re
import threading
import time
from math import ceil
from pathlib import Path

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
IN_USE = Path("/in-use")  # the host's /run/rlark/in-use
MAINTENANCE = Path("/host/maintenance")  # the node tuner's lease, in the host's /run/rlark/s1u (node_tuner.py)
CLAIM_FILE = Path("/host/claim")  # the Run that holds the robot, in the host's /run/rlark/s1u
CLOCK_FILE = Path("/host/clock.json")  # the clock container's last measurement (clock/clock.py)
DRIVER_LOG = Path("/driver-log")  # the host's /opt/astribot_ros/log/astribot_driver: a file per start in error/
PAST_LIMIT = re.compile(r"(astribot_\w+) joint (\d+) (-?[\d.]+) -?[\d.]+ joint encoder position out of limit")
# A clock about to lock: the driver waits for it (at most CLOCK_WAIT_SECONDS), since once it runs the clock only slews.
CLOCK_SETTLING = (None, "slewing", "unreachable", "no_hardware_clock")
CLOCK_WAIT_SECONDS = 30.0
CAMERA_SWITCH = Path("/camera/driver-switch.lock")  # in the Pod's camera directory, which the video container shares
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
RESTARTING = ("lowering", "raising")  # the phases of a restart under way
RESTART_HISTORY = 32  # the restarts started on this host, by (id, holder), that are never run again
DEVICE_MARK = "s1u-device"  # the device layer's (deviceImage) mark while a session is admitted or attached
# The device layer's mark of an attach that only reads the robot (motion not enabled), of the Run it names.
OBSERVATION = "an observation of Run %s is attached to the device layer"


def robot_state(codes, powered_off_s=None, driver_stop_wait_s=0.0):
    """The robot as the vendor's page reads it from the status ``codes`` (None: its monitor is not publishing).
    ``powered_off_s``: seconds since the motors were powered off (by this service's call, or seen off); ``driver_stop_wait_s``: seconds until the
    motors may be powered off after the driver that was running."""
    if codes is None:
        return dict(monitor=False, powered=False, driver=False, emergency_stop=False, ready=False, errors=[], warnings=[],
                    power_level=None, driver_level=None, power_wait_s=0.0, driver_stop_wait_s=0.0)

    def level(module):
        return max((int(code[2]) for code in codes if code.startswith(module)), default=None)

    wait = 0.0 if powered_off_s is None else max(0.0, POWER_OFF_SECONDS - powered_off_s)
    errors = sorted(code for code in codes if code[2] == "2" and code not in WARNINGS)
    return dict(monitor=True, powered=level("12") is not None, driver=level("13") is not None,
                emergency_stop=EMERGENCY_STOP in codes, ready=DRIVER_NORMAL in codes and not errors, errors=errors,
                warnings=sorted(WARNINGS.intersection(codes)),
                power_level=level("12"), driver_level=level("13"), power_wait_s=ceil(wait * 10) / 10,  # never less than what is left
                driver_stop_wait_s=ceil(driver_stop_wait_s * 10) / 10)


def marks():
    """Each component's mark under /run/rlark/in-use: {name: why}."""
    found = {}
    for path in sorted(IN_USE.glob("*")):
        # A component removes its mark whenever it is done, also between the listing and the read: it is gone.
        with contextlib.suppress(FileNotFoundError):
            found[path.name] = path.read_text().strip()[:200]
    return found


def restart_refusal(holder, lease):
    """Why the restart ``holder`` asked for is not run, or "": the claim is another's, a mark is not its Run's, the
    device layer still has a session, or a maintenance holds the robot."""
    held = json.loads(CLAIM_FILE.read_text())["holder"] if CLAIM_FILE.exists() else None
    if held != holder:
        return "the robot is held by %s, not by %s" % (held or "nobody", holder)
    found = marks()
    if found.get(DEVICE_MARK) == OBSERVATION % holder:
        del found[DEVICE_MARK]
    if DEVICE_MARK in found:
        return "a session of the device layer still drives the robot (%s: %s): it is released first" % (
            DEVICE_MARK, found[DEVICE_MARK])
    others = {name: why for name, why in found.items() if not re.search(r"(?<![\w.-])Run %s(?![\w.-])" % re.escape(holder), why)}
    if others:
        return "in use by others: %s" % "; ".join("%s: %s" % mark for mark in others.items())
    return "maintenance: %s" % lease["why"] if lease and lease["kind"] else ""


@contextlib.contextmanager
def camera_switching():
    """The camera driver's stop and start one at a time across the Pod's containers (the video container's ladder and
    revival, this one's repair): a restart's stop is not answered with a start before its own."""
    with open(CAMERA_SWITCH, "w") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        yield


def restart_camera_driver(call, stop=True):
    """The vendor's camera driver stopped (``stop``) and started; ``call(value)`` answers (success, message). A driver
    that does not run (after a boot) has nothing to stop: only the start must succeed."""
    with camera_switching():
        if stop:
            call(False)
            time.sleep(2.0)
        success, message = call(True)
    if not success:
        raise RuntimeError(message)


def maintenance():
    """The node tuner's lease as it stands now: None before the tuner's first word since the host booted, else
    {"kind": "" (no maintenance) | host | kubelet | payload, "power", "why", "held"}. A lease the tuner has not
    renewed until its "until" is over."""
    if not MAINTENANCE.exists():
        return None
    lease = json.loads(MAINTENANCE.read_text())
    return lease if lease["kind"] and time.time() < lease["until"] else dict(kind="")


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


class Power:
    """The vendor's status codes and its three services; ``call(service, value)`` answers (success, message)."""

    def __init__(self, call, record=None, driver_stop_seconds=0.0, hardware_serves=lambda: True):
        # Whether the hardware's own service is there: the vendor's power_on before it (a boot) is lost without a word.
        self.hardware_serves = hardware_serves
        self.call = call
        self.codes, self.codes_at, self.powered_off_at = [], -float("inf"), None
        self.errors_since = None  # since when the vendor's codes have held an error without a break
        self.last_errors = []  # the error codes of the last publication that had any: why a driver that fell did
        # When the driver was last seen running, and how long after it the motors keep their power.
        self.driver_at, self.driver_stop_seconds = -float("inf"), driver_stop_seconds
        # When the driver's process was last seen to end, and when the hardware last reported its own code.
        self.gone_at, self.hardware_at, self.unreported = -float("inf"), None, 0  # publications since the last report
        self.process = None  # the driver's process, while it lives
        self.changed = threading.Event()  # something the convergence goes by changed (follow)
        self.lock = threading.Lock()  # one button at a time
        # Kept on the host (``record``; None: in memory only) for while the API server is away: the desired state, the
        # one the robot was last lowered to, the label as last read (None: never read, the robot is left as it is),
        # the label a Run used the robot under (wanted ready while it still reads that) and the Run a person lowered
        # the robot under (yielded: kept from it until its desired state is set again or another Run holds it).
        self.record = record
        self.desired, self.applied, self.label, self.used, self.yielded = "ready", "ready", None, None, None
        self.leased = False  # a maintenance's lease lowers the robot: it is taken from its Run meanwhile
        if record is not None and record.exists():
            kept = json.loads(record.read_text())
            self.desired, self.applied, self.label, self.used, self.yielded = (
                kept["desired"], kept["applied"], kept["label"], kept["used"],
                kept.get("yielded"))  # power.json written before yielded was persisted lacks it
        # The last restart a holder asked for (published as RESTARTED) and the (id, holder) of the last RESTART_HISTORY
        # started, kept beside the record: none is ever run again; one under way when this service stopped failed.
        self.restart, self.started = None, []
        self.restarts = record and record.with_name("restarts.json")
        if self.restarts is not None and self.restarts.exists():
            kept = json.loads(self.restarts.read_text())
            self.restart, self.started = kept["last"], [tuple(started) for started in kept["started"]]
            if self.restart["phase"] in RESTARTING:
                self.restart = dict(self.restart, phase="failed", error="the power service restarted during it",
                                    at=time.time())
        self.saving = threading.Lock()  # the restart's thread writes its record too
        self.mirroring = threading.Lock()  # the claim file is written from the watch, the convergence and the pose
        # Why nothing converges now; the recoveries.
        self.waiting, self.recovered = "", []
        self.pose = None  # its home movement (Pose), stopped before the robot is lowered or brought up for a Run
        # The repair pipeline (repair.py; None: none) and the step of it under way, while which nothing else acts.
        self.repair, self.repairing = None, ""
        self.past_limit = None  # (part, joint, position) the driver ended on: repair.py moves it back
        # The Node as last watched: {"labels", "annotations"}, empty until it was read (watch).
        self.node = {}
        self.tried, self.pause, self.retry_at, self.converged = None, 0.0, 0.0, False
        self.attempts = 0  # sends of self.tried that did not take: the repair pipeline takes over a driver that falls
        self.clock_wait_at = None  # since when driver_on waits for the clock
        self.steady_at, self.down = None, (None, 0.0)  # up since; the last step down, and when it may be sent again

    def keep(self, desired, applied):
        self.desired, self.applied = desired, applied
        self.save()

    def save(self):
        if self.record is None:
            return
        with self.saving:
            self.record.with_suffix(".new").write_text(json.dumps(dict(
                desired=self.desired, applied=self.applied, label=self.label, used=self.used, yielded=self.yielded)) + "\n")
            os.replace(self.record.with_suffix(".new"), self.record)

    def taken(self, holder):
        """Whether RLark takes the robot from the Run ``holder`` now: a person's home press, a lowering made while it
        held the robot, a maintenance that lowers it or a step of the repair pipeline."""
        return bool(holder) and (holder == self.yielded or self.leased or bool(self.repairing)
                                 or bool(self.pose and self.pose.taking))

    def mirror(self):
        """The claim of the Node as last watched into CLAIM_FILE for the device layer, withheld while RLark takes the
        robot: the device layer ends the Run's session within a control tick (its robot stopped and held, its control
        handed back) and admits none of it until the claim is back."""
        holder = self.node.get("labels", {}).get(CLAIM)
        with self.mirroring:
            if holder and not self.taken(holder):
                CLAIM_FILE.with_suffix(".new").write_text(json.dumps(dict(holder=holder)))
                CLAIM_FILE.with_suffix(".new").replace(CLAIM_FILE)
            else:
                CLAIM_FILE.unlink(missing_ok=True)

    def save_restart(self):
        if self.restarts is None:
            return
        with self.saving:
            self.restarts.with_suffix(".new").write_text(json.dumps(dict(last=self.restart, started=self.started)) + "\n")
            os.replace(self.restarts.with_suffix(".new"), self.restarts)

    def receive(self, text):
        """One publication of the status codes (comma-separated); those of a driver that just ended are not its."""
        now, before = time.monotonic(), self.codes
        self.unreported += 1
        off = self.hardware_at is not None and self.unreported > MOTORS_PUBLICATIONS
        self.codes, self.codes_at = [code for code in text.split(",") if code and not (
            code.startswith("13") and now - self.gone_at < GONE_SECONDS or code.startswith("12") and off)], now
        if any(code.startswith("13") for code in self.codes):
            self.driver_at = self.codes_at
        if (self.powered_off_at is not None and now - self.powered_off_at < POWER_OFF_SECONDS
                and any(code.startswith("12") for code in before) and not any(code.startswith("12") for code in self.codes)):
            # The vendor counts its 10 s from when the motors go off, a moment after our power_off returned: a
            # power_on sent 10 s after the call was ignored, and its retry came 15 s later.
            self.powered_off_at = now
        errors = [code for code in self.codes if code[2] == "2" and code not in WARNINGS]
        if errors:
            self.last_errors = errors
        if sorted(self.codes) != sorted(before):
            self.changed.set()

    def hardware(self, codes):
        """One publication of the hardware's own codes: while it answers, the motors are on."""
        if any(str(code).startswith("12") for code in codes):
            self.hardware_at, self.unreported = time.monotonic(), 0
            if self.gone_at + HEALTH_SECONDS < self.hardware_at < self.gone_at + GONE_SECONDS:
                self.changed.set()

    def ended(self):
        """The driver's process ended: on a joint past its limit, when its start's error log says so."""
        self.process, self.driver_at, self.gone_at = None, time.monotonic(), time.monotonic()
        logs = sorted((DRIVER_LOG / "error").glob("log_error_*.log"), key=lambda path: path.stat().st_mtime)
        found = PAST_LIMIT.findall(logs[-1].read_text(errors="replace")) if logs else []
        self.past_limit = (found[-1][0], int(found[-1][1]), float(found[-1][2])) if found else None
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
        if action in LOWERS and self.pose:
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
        if action == "bring_up" and self.taken(self.node.get("labels", {}).get(CLAIM)):
            # RLark takes the robot: a session admitted just before its claim was withheld does not bring it back up.
            return 409, dict(reason="taken", state=self.state())
        if action == "bring_up" and self.pose:
            self.pose.halt(action)  # a Run attaches: it marked the robot in use before this, so nothing starts after it
            if self.pose.roll_call and self.pose.roll_call.active():
                return 409, dict(reason="roll_call_stop_unconfirmed", state=self.state())
        with self.lock:
            state, lease = self.state(), maintenance()
            if self.restarting() or self.repairing:
                return 409, dict(reason="restarting" if self.repairing == "" else "repairing: %s" % self.repairing,
                                 state=state)
            if action in RAISES and lease and lease["kind"]:
                return 409, dict(reason="maintenance: %s" % lease["why"], state=state)
            if action in ("bring_up", "shut_down"):
                try:
                    answer = self.bring_up(sleep) if action == "bring_up" else self.shut_down(sleep, force)
                except Exception as error:
                    return 503, dict(detail="vendor service failed: %s" % error, state=self.state())
                if action == "bring_up" and answer[0] == 200:
                    # A Run uses the robot: wanted ready from now on, until its desired state is set again at RLark.
                    self.used = self.label
                    self.keep("ready", "ready")
                return answer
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
        while DEVICE_MARK in marks():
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

    def shut_down(self, sleep, force=False):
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
        refused = None if state["powered"] else refusal("power_on", state)
        if refused:
            return 409, dict(reason=refused, state=state)
        if not state["powered"]:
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

    def restarting(self):
        return self.restart is not None and self.restart["phase"] in RESTARTING

    def restart_step(self, request, sleep=time.sleep):
        """A restart the holder asked for (``request``: the Node's RESTART) started on a thread of its own, unless it
        is one of those started already (kept on the host before each runs) or one runs."""
        if request is None or self.restarting() or (request["id"], request["holder"]) in self.started:
            return
        with self.lock:
            self.restart = dict(id=request["id"], level=request["level"], holder=request["holder"], phase="lowering",
                                error="", at=time.time())
            self.started = (self.started + [(request["id"], request["holder"])])[-RESTART_HISTORY:]
            self.save_restart()
        print("%s restart %s (%s) for %s" % (time.strftime("%F %T"), request["id"], request["level"], request["holder"]),
              flush=True)
        threading.Thread(target=self.restart_run, args=(maintenance(), sleep), daemon=True).start()

    def restart_run(self, lease, sleep):
        """The restart in self.restart: the driver stopped and the arms let sink, for level power the motors off for
        POWER_OFF_SECONDS (lower), then up to ready (bring_up)."""
        restart = self.restart

        def phase(name, error=""):
            self.restart = dict(restart, phase=name, error=error, at=time.time())
            self.save_restart()
            if error:
                print("%s restart %s failed: %s" % (time.strftime("%F %T"), restart["id"], error), flush=True)

        state = self.state()
        refused = restart_refusal(restart["holder"], lease) or (
            "the vendor's system monitor does not answer" if not state["monitor"] else
            "emergency stop" if state["emergency_stop"] else
            "repair %s under way" % self.repairing if self.repairing else "")
        if refused:
            return phase("failed", refused)
        try:
            failed = self.lower(restart["level"] == "power", sleep)
            if failed:
                return phase("failed", failed)
            phase("raising")
            status, answer = self.bring_up(sleep)
        except Exception as error:  # the vendor's service is gone or failed
            return phase("failed", "vendor service failed: %s" % error)
        if status != 200:
            return phase("failed", answer.get("reason") or answer["detail"])
        phase("done")

    def summary(self):
        """What the robot is now, in a word (the Node's label STATE)."""
        state = self.state()
        if not state["monitor"]:
            return "unknown"
        if state["emergency_stop"]:
            return "estop"
        if not state["errors"]:
            self.errors_since = None
        elif self.errors_since is None:
            self.errors_since = time.monotonic()
        if self.errors_since is not None and time.monotonic() - self.errors_since >= FAULT_SECONDS:
            return "fault"
        return "ready" if state["driver"] else "powered" if state["powered"] else "off"

    def converge(self, label, now, lease):
        """One step towards the desired state: that of ``label`` (the Node's label WANTED, "<state>" or
        "<state>.<when>"; anything else reads ready), or ready while the label is still the one a Run used the robot
        under; under a held ``lease`` (maintenance()) the lower of it and the lease's. ``now`` is a monotonic time. At
        most one of the vendor's services is called; ``waiting`` says why none is."""
        self.waiting = ("the Node has not been read: the desired state is not known" if label is None else
                        "restart %s: %s" % (self.restart["id"], self.restart["phase"]) if self.restarting() else
                        "repair: %s" % self.repairing if self.repairing else "")
        if self.waiting:
            return
        if label != self.used:
            self.used = None  # set again at RLark since the Run: the label's state is in force
        desired = label.split(".")[0] if self.used is None else "ready"
        desired = desired if desired in DESIRED else "ready"
        if desired != self.desired or label != self.label:
            self.label = label
            self.yielded = self.node.get("labels", {}).get(CLAIM) if desired != "ready" else None
            # A press lowers the robot to its state even if it was lowered to it before: it may have been started at
            # the vendor's page since. applied "ready" stands for "not lowered since the press" (ready lowers nothing).
            self.keep(desired, self.applied if desired == "ready" else "ready")
            self.mirror()
            self.tried, self.down = None, (None, 0.0)
        state = self.state()
        if not state["monitor"]:
            self.waiting = "the vendor's system monitor does not answer"
            return
        # What the robot is converged on now: its desired state, or less while a maintenance holds it.
        lowered = bool(lease) and lease.get("held") and DESIRED.index(lease["power"]) < DESIRED.index(desired)
        if bool(lowered) != self.leased:
            self.leased = bool(lowered)
            self.mirror()
        with self.lock:
            self.waiting = self.step(state, desired, lease["power"] if lowered else desired, lowered, now, lease)

    def step(self, state, wanted, desired, lowered, now, lease):
        """converge's step under the lock towards ``desired`` (``wanted``, or a held lease's lower state): why none."""
        down = ("driver_off" if state["driver"] and desired != "ready" else
                "power_off" if state["powered"] and desired == "off" else None)
        # A held lease lowers the robot also when it was lowered to its desired state before and started at the
        # vendor's page since: left alone, it would keep the maintenance waiting for good.
        if desired != self.applied or (down and lease and lease.get("held")):
            if down:
                return self.step_down(down, state, desired, lowered, now, lease)
            # What it comes back up from was asked for: bringing it up again is no recovery.
            self.keep(wanted, desired)
            self.converged = False
        up = ("power_on" if desired != "off" and not state["powered"] else
              "driver_on" if desired == "ready" and not state["driver"] else None)
        if lease and lease["kind"]:
            return "maintenance: %s" % lease["why"]
        if up is None:
            self.converged, self.clock_wait_at = True, None
            self.steady_at = now if self.steady_at is None else self.steady_at
            if now - self.steady_at >= STEADY_SECONDS:
                self.tried, self.past_limit = None, None
            return ""
        self.steady_at = None
        refused = self.up_refusal(up, state, now, lease)
        if refused:
            return refused
        if up != self.tried:  # the step before took: this one is a first attempt
            self.tried, self.pause, self.retry_at, self.attempts = up, RETRY_SECONDS[up], 0.0, 0
        if now < self.retry_at:
            # A driver that falls at once falls on the hardware's codes (a motor's undervoltage), only for a moment.
            return "%s asked for; again %d s after it if it does not take%s" % (
                up, self.pause / 2, "; last error codes %s" % ",".join(self.last_errors) if self.last_errors else "")
        print("%s %s: the desired state is %s and the robot is %s" % (
            time.strftime("%F %T"), up, desired, self.summary()), flush=True)
        if self.converged:  # it was as desired and fell from it: a recovery, for people to read
            self.recovered = (self.recovered + [dict(at=time.time(), action=up, was=self.summary())])[-5:]
        self.send(up)
        self.retry_at, self.pause, self.attempts = now + self.pause, min(self.pause * 2, RETRY_LIMIT), self.attempts + 1
        return ""

    def step_down(self, down, state, desired, lowered, now, lease):
        """Lowered by a person or for a maintenance, whatever marks the robot in use, once the device layer has
        released the Run's session (its claim withheld): the driver, then the motors."""
        if DEVICE_MARK in marks():
            return "%s waits for the device layer to release the Run's session" % down
        if down == "power_off" and state["driver_stop_wait_s"] > 0:
            return "power_off waits: the arms sink for %.0f s after the driver's stop" % self.driver_stop_seconds
        if down == self.down[0] and now < self.down[1]:
            return "%s: asked for" % down
        print("%s %s: %s" % (time.strftime("%F %T"), down, "maintenance: %s" % lease["why"] if lowered else
                             "the desired state is %s" % desired), flush=True)
        self.send(down)
        self.tried, self.down = None, (down, now + DOWN_RETRY_SECONDS)
        return ""

    def up_refusal(self, up, state, now, lease):
        """Why the step ``up`` is not sent now, or ""."""
        if lease is None:
            return "the node tuner has not said yet whether this boot needs a maintenance"
        if state["emergency_stop"] or state["errors"]:
            return "emergency stop" if state["emergency_stop"] else "errors %s" % ",".join(state["errors"])
        if up == "driver_on" and state["power_level"] not in (0, 1) or up == "power_on" and state["power_wait_s"] > 0:
            return "the motors are not ready for %s yet" % up
        if up == "driver_on" and self.process is not None:
            # It says nothing any more and its process lives on: the vendor starts no second one.
            if self.down[0] != "driver_off" or now >= self.down[1]:
                print("%s driver_off: the driver's process %d hangs" % (time.strftime("%F %T"), self.process), flush=True)
                self.down = ("driver_off", now + DOWN_RETRY_SECONDS)
                self.send("driver_off")
            return "driver_off: the driver's process hangs"
        if up == "driver_on" and self.hardware_at is not None and self.hardware_at < self.gone_at + HEALTH_SECONDS:
            return "driver_on: the hardware has not reported since the driver's end"
        if up == "power_on" and not self.hardware_serves():
            return "power_on: the vendor's hardware service is not there yet"
        if up != "driver_on":
            return ""
        # The clock is jumped only while the driver is stopped: within a millisecond of the site's before the
        # driver starts (after a power cut above all), whoever holds the robot, rather than slewing under it.
        clocked = json.loads(CLOCK_FILE.read_text()).get("state") if CLOCK_FILE.exists() else None
        self.clock_wait_at = now if self.clock_wait_at is None else self.clock_wait_at
        if clocked in CLOCK_SETTLING and now - self.clock_wait_at < CLOCK_WAIT_SECONDS:
            return "driver_on waits for the clock to lock to the site's (%s)" % (clocked or "not measured")
        return ""
