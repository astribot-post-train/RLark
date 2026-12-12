"""The S1U's power, driver start and restart without the vendor's page (user 11-12): the three buttons of Astribot's
control centre (电源 / 启动 / 重启) as a service of the Addon s1u-robot on every S1U robot x86, for RLark's API.

It does what the vendor's web server does behind those buttons, nothing else: one std_srvs/SetBool call to the
vendor's system monitor, which runs the vendor's own scripts.

    电源  /astribot_system_monitor/power_command   True: joint motors on, False: off
    启动  /astribot_system_monitor/driver_command  True: astribot_driver and its activation, False: stop it
    重启  /astribot_system_monitor/reboot_command  True: motors off, the Orin restarted, then this x86

The vendor's services answer at once, before anything has happened, and check nothing; the checks are in the vendor's
page, and so here (refusal): the driver starts only on powered motors, the motors go off under a running driver only
when forced, and come on again no sooner than 10 s after they went off. The way to off is the model's own (user 11-16):
the driver stopped first, under which the arms sink slowly, and the motors off no sooner than the node profile's
S1U_DRIVER_STOP_SECONDS after the driver was last seen running; every power-off here waits for that, a button's (409
driver_stop_wait, forced or not: force only overrides the vendor page's own refusals), shut_down's and the
convergence's. On the Node a robot lowered from ready to off reads powered while its arms sink. Nothing here waits
for a Run that holds or uses the robot (user 12-08, 12-10: RLark is bound by no Run): a press on the socket is not refused for
it, and a person's lowering of the desired state, a repair step, a maintenance and a person's home press or roll call
take the robot
from the Run that holds it (Power.mirror withholds its claim from the device layer, which ends the Run's session, its
robot stopped and held, and admits none of it meanwhile), act once that session is released, and give it back after.
The state is the vendor's: its system
monitor publishes every component's status codes (/astribot_error_code/multi_error_code, 30 Hz); a code's digits are
module (12 power and hardware, 13 driver), level (0 normal, 1 warning, 2 error) and part. A code in WARNINGS is of
level 2 but no error: it is reported as a warning, never a fault.

It speaks ROS itself (rospy, the vendor's noetic) to the robot's master at S1U_ROS_IP_ADDRESS, as a node at that address
(the container is on the host's network). It listens on a Unix socket only (S1U_SERVICE_SOCKET); RLark reaches it on
the node and decides who may press, and records who did.

    GET  /power   the state: monitor, powered, driver, emergency_stop, ready, errors, warnings, power_level, driver_level, power_wait_s,
                  driver_stop_wait_s, restart (the last restart asked for at RLark and its phase, or null), desired
                  (off | powered | ready, the desired state in force), waiting (why it is not converging now, "" when
                  nothing waits), station (the Node's label rlark.io/station, "S03", or null) and station_mark (the
                  Node's record rlark.io/station-mark-set, {mark: disabled | repair, reason, by, at}, or null), the
                  last two from the Node as last watched
    POST /power   {"action": power_on | power_off | driver_on | driver_off | restart | bring_up | shut_down,
                   "force": false, "reason": "..."}: 200 {sent, value, success, message, state}; 409 {reason, state}
                   when refused; 400 when force comes without a reason; 503 when the vendor's service failed; 504 when
                   bring_up did not end ready or shut_down did not end off
bring_up is from off to ready in one press (the motors, once their POWER_OFF_SECONDS off are over, then the driver),
shut_down the way back (the driver, then the motors).

    POST /pose    the vendor page's 初始姿势 (Home Pose) in one press, and its stop:
                  {"action": "check"}: whether the robot may move now; 200 {before}, a permit of PERMIT_SECONDS
                  {"action": "start", "before": <the permit>}: 202 {moving: true}; the movement goes on by itself
                  {"action": "stop"}: 200 {moving: whether it was moving}; 503 when the vendor did not take the stop
                  409 {reason, state} when check or start is refused: vendor_monitor_down, desired (not wanted ready),
                  estop, fault: <codes>, not_powered, driver_not_running, teleoperation, restarting, maintenance: <why>,
                  moving, just_stopped, expired (the permit); a Run's claim or use refuses none (the press takes the
                  robot from it, and moves it after RELEASE_SECONDS whether its session was released or not); check also
                  control_unknown (the vendor's control process does not answer), control_source: <one that is neither
                  the vendor's page nor an SDK program> and control_not_ready (it has not built its robot yet)

The movement is the vendor's control process's (S1U_ROS_IP_ADDRESS:5143; its web server on 5141 answers success whatever
became of a message), watched here in its place of the hand on the vendor's button (Pose): it stops on a stop, on any
refusal above, when the control source leaves the page, when the joints are not read for half a second and after
MOVE_SECONDS. A stop wins over every start: for QUIET_SECONDS after it nothing starts (a permit issued before it has
expired by then), and while the robot moves pose_stop is repeated until it was for that long since the vendor first
took one, because the vendor's own collision check runs before its movement and outlasts a single pose_stop, and a
control process that was blocked begins that check only once it answers again. How it stands is "pose" in the annotation
rlark.io/power: {phase, reason, at}, phase moving | stopping | arrived | stopped (reason: a refusal, stop, control_lost,
joints_lost, control_not_taken, service_restarted, or the action that lowers or takes the robot) | failed (not_arrived,
vendor_failed, not_stopped: it still moves, is not known to lie still or the vendor took no stop, press the emergency
stop; a stop is sent to the vendor all the same and nothing starts, until it took one and lies still or its driver is
gone, which makes it what it was stopped for).

What the robot should be is its desired state (user 11-15: "RLark keeps a state: whether the user wants the robot
powered with its driver running or not, also while the robot is in no Run; when the driver is found down and the user
wants it up, RLark starts it"). It is RLark's, on the robot's Node object:

    label       rlark.io/robot-power   off | powered | ready (powered with the driver running), optionally followed
                                       by "." and when it was set ("off.1794729000": the node page writes it so, and
                                       setting the same state again is a new value). The management plane's label
                                       (set on its node page or through the Gateway; it reaches the Node by RLark's
                                       label sync). Without it a robot is wanted ready: one that just joined is
                                       powered and its driver started with nobody pressing anything.
    label       rlark.io/power-desired the desired state in force: the label's, or ready since a Run used the robot
    label       rlark.io/power-state   what the robot is now: off | powered | ready | estop | fault | unknown
    annotation  rlark.io/power         {"desired", "state", "waiting": why it is not converging now, "recovered": the
                                       last times this service brought the robot back to its desired state,
                                       "pose": the last home movement (POST /pose), "pose_waiting": why a robot wanted
                                       home is not there (pose-state waiting, away or released), "errors": the vendor's
                                       codes of level 2 (error) the state is fault for,
                                       "warnings": those of WARNINGS present}
    label       rlark.io/robot-claim   the Run that holds the robot (the management plane's label, granted, renewed
                                       and ended by the Gateway). Mirrored to the host's /run/rlark/s1u/claim as
                                       {"holder"}, no file while nobody holds the robot, within a moment of its
                                       change: the Node is watched (watch).

This service converges the robot on it, for as long as the x86 is up (converge): the moment the Node's label, the
vendor's codes or the driver's process changes, and every LOOK_SECONDS for what only time or a file changes:
- up, always: wanted powered or ready and the motors are off, they are powered; wanted ready and the driver is down
  (it crashed, someone stopped it at the vendor's own page), it is started. Each such recovery is recorded. The end of
  the driver's process is known at once (a pidfd of the process behind its node; the vendor's codes say it 0.8 s
  later), and the driver started again as soon as the hardware has reported itself healthy after it (30 Hz), so about
  0.1 s later. Not while the emergency stop is pressed or the hardware reports an error: the robot stays in that named
  state and converges once it is cleared. An attempt that does not take is repeated after RETRY_SECONDS, then twice
  that, up to 10 minutes; a driver that does not stay up for STEADY_SECONDS counts as one that did not take.
- down, only when a person lowers the desired state: the driver is stopped, the motors powered off, once, whatever
  marks the robot in use. Lowered while a Run holds the robot, that Run is kept from it (its claim withheld, yielded)
  until its desired state is set again or another Run holds it, and the steps down wait for the device layer to
  release its session. A press lowers the robot even to the state it was last lowered to (one started at the vendor's
  page since). A robot wanted off or powered that is found higher is otherwise left alone, except under a
  maintenance's held lease.
- a Run that uses the robot brings it up whatever is desired (the device layer's bring_up on the socket when a
  Station attaches), and from then on the robot is wanted ready, after the Run too (user 11-15), until a person sets
  its desired state at RLark again.
- for a maintenance (the node tuner's: a restart of the robot or of kubelet, the Orin's switch of a payload, the
  jump of its clock), the robot is lowered and kept from sessions without its desired state being touched: a Run that
  holds it is taken from it (its claim withheld, as for a person's lowering) and given it back once the lease ends. The tuner's lease on the host
  (/run/rlark/s1u/maintenance: kind, power, why, held, until) says so: while it stands every press that would raise
  the robot is refused (409 "maintenance: <why>": a session that attaches is told so), and once it is held the robot
  is converged on the lower of its desired state and the lease's "power", whoever marks it in use. When the lease ends (the maintenance is over, the host
  restarted, the tuner did not renew it), the robot is brought back to its desired state: one a person powered off
  stays off.
- a restart the Run that holds the robot asks for at RLark (the Node's annotation rlark.io/robot-restart: {id,
  level, holder}, written by the Gateway's POST nodes/{name}/robot-restart; restart_step) runs once per id and holder
  (the last RESTART_HISTORY started are kept on the host before each runs, so neither a restart of this service nor
  an older request written again runs one twice), its desired state untouched: the driver stopped and the arms let
  sink (the node profile's S1U_DRIVER_STOP_SECONDS), for level power the motors off for POWER_OFF_SECONDS, then
  brought up again to ready. Only while the claim names that holder, every component's mark under /run/rlark/in-use
  names its Run ("... Run <holder> ...", the holder not followed or preceded by a word character, "." or "-"), the
  device layer has no session that may move the robot (its mark DEVICE_MARK: a session drives the robot until it is
  released, whoever asked; the holder's own observation, OBSERVATION, moves nothing and stays, the arms lowered under
  it), no maintenance holds the robot and no step of the repair pipeline runs; otherwise it fails with the reason. Nothing else lowers or raises the robot meanwhile
  (the convergence waits, a press is refused "restarting"). Its progress is the annotation rlark.io/power.restart,
  {id, level, holder, phase: lowering | raising | done | failed, error, at}, and "restart" in rlark.io/power.
- not up before the tuner's first word since the host booted (no lease file yet): a robot whose node profile needs
  a restart, a new one's first of all, gets it before its motors are ever on.
Powering a robot off for good is done at RLark: with the desired state still ready, a power-off at the vendor's page
is recovered from. The last desired state seen is kept on the host (S1U_POWER_STATE) for while the API server is away.
On the socket, a press that lowers the robot below its desired state is refused (409 desired).
"""
import contextlib
import ctypes
import fcntl
import json
import os
import re
import select
import signal
import socket
import socketserver
import sqlite3
import ssl
import sys
import threading
import traceback
import time
from http.client import HTTPException
from http.server import BaseHTTPRequestHandler
from math import ceil
from pathlib import Path
from urllib.request import Request, urlopen
from xmlrpc.client import ServerProxy

import repair
from roll_call import Adapter as RollCallAdapter, RollCall

SERVICES = {"power_on": ("power_command", True), "power_off": ("power_command", False),
            "driver_on": ("driver_command", True), "driver_off": ("driver_command", False),
            "restart": ("reboot_command", True)}
EMERGENCY_STOP, DRIVER_NORMAL = "12200100", "13000000"
# Of level 2 but not in the vendor's error map, with the robot working under it for hours: the driver's warning, as
# Fleet's device layer reads it. Counted as an error it repaired and called for robots that were fine.
WARNINGS = {"12260000"}
POWER_OFF_SECONDS = 10.0  # the vendor's page: "关节电机下电后需等待10s后方可上电"
# A fault is an error code held this long: the driver's 12260000, which its vendor's error map does not name, comes
# for under a second every 30 s on a robot that works.
FAULT_SECONDS = 3.0
CODES_SECONDS = 0.5  # the vendor's monitor publishes at 30 Hz
# The hardware reports at 30 Hz while the motors are on, and its code stays in the monitor's publications for 0.8 s after
# it: without a report during this many of them (0.3 s; counted, not timed: a stall of this process is no loss of power)
# the motors are off.
MOTORS_PUBLICATIONS = 9
TOPIC = "/astribot_error_code/multi_error_code"
HARDWARE_TOPIC, DRIVER_TOPIC = "/astribot_error_code/device_driver", "/astribot_error_code/control_driver"
HARDWARE_SERVICE = "/hardware_request_service"
PIDFD_OPEN = 434  # the system call (Python 3.8 has no os.pidfd_open)
IN_USE = Path("/in-use")  # the host's /run/rlark/in-use
MAINTENANCE = Path("/host/maintenance")  # the node tuner's lease, in the host's /run/rlark/s1u (node_tuner.py)
CLAIM_FILE = Path("/host/claim")  # the Run that holds the robot, in the host's /run/rlark/s1u
CLOCK_FILE = Path("/host/clock.json")  # the clock container's last measurement (clock/clock.py)
DRIVER_LOG = Path("/driver-log")  # the host's /opt/astribot_ros/log/astribot_driver: a file per start in error/
VENDOR_CONFIG = Path("/vendor-config")  # the host's /etc/astribot_config/controller_config_s1
PAST_LIMIT = re.compile(r"(astribot_\w+) joint (\d+) (-?[\d.]+) -?[\d.]+ joint encoder position out of limit")
# A clock about to lock: the driver waits for it (at most CLOCK_WAIT_SECONDS), since once it runs the clock only slews.
CLOCK_SETTLING = (None, "slewing", "unreachable", "no_hardware_clock")
CLOCK_WAIT_SECONDS = 30.0
CAMERA_SWITCH = Path("/camera/driver-switch.lock")  # in the Pod's camera directory, which the video container shares
RAISES = ("power_on", "driver_on", "bring_up")
BRING_UP_SECONDS = 60.0
SHUT_DOWN_SECONDS = 30.0
# The desired states, and what each button needs the robot to be wanted at most (a press below the desired state is
# RLark's to make, by lowering it).
DESIRED = ("off", "powered", "ready")
OPERATOR_PREFIX = "station.rlark.io/operator-command-"
OPERATOR_READY = "station.rlark.io/operator-power-pose"
OPERATOR_HOLD_READY = "station.rlark.io/operator-hold"
OPERATOR_HOLD_HANDLED = "station.rlark.io/operator-hold-handled"
OPERATOR_HOLD_REPORT = "station.rlark.io/operator-hold-report"
OPERATOR_POSE_HANDLED = "station.rlark.io/operator-pose-handled"
LOWERS = {"driver_off": "powered", "power_off": "off", "shut_down": "off", "restart": "off"}
RETRY_SECONDS, RETRY_LIMIT = dict(power_on=15.0, driver_on=10.0), 600.0  # the vendor takes 8 s and 3 s
STEADY_SECONDS = 20.0
DOWN_RETRY_SECONDS = 5.0  # a step down whose effect the codes do not show yet is asked for again after this
LOOK_SECONDS, SERVICE_SECONDS = 0.2, 5.0  # between looks; after a failure of the vendor's service
# The end of the driver: its codes stay in the monitor's publications for 0.8 s after it, and the hardware's code
# counts as reported after it once it is this much younger (the code's own period is 33 ms).
GONE_SECONDS, HEALTH_SECONDS = 1.0, 0.1
CONTROL_PORT = 5143  # the vendor's control process
PERMIT_SECONDS, QUIET_SECONDS = 3.0, 5.0  # the permit of a check; after a stop nothing starts (longer than any permit)
MOVE_SECONDS = 10.0  # the vendor's movement takes at most 5 s, and its collision check
STOP_PERIOD = 0.25  # between the pose_stops repeated while the movement is being stopped
TAKEN_BACK_SECONDS = 0.6  # the vendor takes a pose_stop back 0.5 s after it; a movement started before that is lost
# The home pose (the vendor's move_to_home): the arms and the head; the torso's differs with the motors' version, and it
# is only looked at for being at rest.
HOME = [0.159, -0.022, -1.42, 1.66, -0.345, 0.115, 0.125, -0.159, -0.022, 1.42, 1.66, 0.345, 0.115, -0.125, 0.0, 0.0]
HOME_RADIANS, MOVED_RADIANS, STILL_RADIANS = 0.05, 0.02, 0.01
# The head comes to rest further from HOME than the arms (12-02: its pitch 0.06 to 0.09 rad off on robots at home whose
# arms were within 0.004 rad): it is held to this, the arms to HOME_RADIANS.
HEAD_RADIANS = 0.15
TOLERANCE = [HOME_RADIANS] * 14 + [HEAD_RADIANS] * 2
UNMOVED_SECONDS = 6.0  # a robot that has not moved by then was at home already
# A movement that takes the robot from its Run waits this long for the device layer to release the Run's session (its
# chunk stops at the next control tick; the release stops and holds the robot and closes its capture).
RELEASE_SECONDS = 15.0
ACCOUNT = "/var/run/secrets/kubernetes.io/serviceaccount"
ANNOTATION, STATE, WANTED = "rlark.io/power", "rlark.io/power-state", "rlark.io/robot-power"
IN_FORCE, CLAIM = "rlark.io/power-desired", "rlark.io/robot-claim"
STATION, STATION_MARK, CALL = "rlark.io/station", "rlark.io/station-mark-set", "rlark.io/robot-call"
CALL_MUTE = "rlark.io/robot-call-mute"
WANTED_POSE, POSE_STATE = "rlark.io/robot-pose", "rlark.io/pose-state"
WATCH_RETRY_SECONDS = 0.5  # the first wait after a watch or write of the Node failed
# The desired pose is looked at every POSE_CHECK_SECONDS, every POSE_AWAY_SECONDS while home is wanted and the robot is
# not there (so that it sets off within a second of its driver coming up), and at once at a new press.
POSE_CHECK_SECONDS, POSE_AWAY_SECONDS, POSE_RETRY_SECONDS = 5.0, 1.0, 30.0
# What takes a robot over while its home is wanted (user 12-03: external control, a Run, a batch test): the robot leaves
# its desired home (pose-state released) until a later press, rlark.io/robot-pose "home.<when>" set anew. A press takes
# the robot from a Run once (user 12-08), home, and the Run takes it over again after.
RELEASES = ("control_source", "teleoperation", "claimed", "in_use")
RESTART, RESTARTED = "rlark.io/robot-restart", "rlark.io/power.restart"
RESTARTING = ("lowering", "raising")  # the phases of a restart under way
RESTART_HISTORY = 32  # the restarts started on this host, by (id, holder), that are never run again
DEVICE_MARK = "s1u-device"  # the device layer's (deviceImage) mark while a session is admitted or attached
# The device layer's mark of an attach that only reads the robot (motion not enabled: a Station's env between captures,
# Fleet's device/session.py), of the Run it names.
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


def in_use():
    """Why the robot is in use now (each component's mark), or ""."""
    return "; ".join("%s: %s" % mark for mark in marks().items())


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
        # The desired state as last read from the Node and the one the robot was last lowered to, on the host (None:
        # in memory only) for while the API server is away and through restarts.
        self.record = record
        self.desired, self.applied = "ready", "ready"
        # The label's value as last read, and the value a Run used the robot under: while the label still reads that,
        # the robot is wanted ready.
        # The label is None until the Node has been read once or a kept state says what it was: a robot whose desired
        # state is not known is left as it is.
        self.label, self.used = None, None
        # The Run a person lowered the robot under (user 12-08: RLark is not bound by a Run): kept from the robot until
        # its desired state is set again or another Run holds it (taken).
        self.yielded = None
        self.leased = False  # a maintenance's lease lowers the robot: it is taken from its Run meanwhile
        if record is not None and record.exists():
            kept = json.loads(record.read_text())
            self.desired, self.applied, self.label, self.used = kept["desired"], kept["applied"], kept["label"], kept["used"]
            self.yielded = kept.get("yielded")  # a record written before yielded was kept has none
        # The last restart a holder asked for and what became of it (published as RESTARTED), and the (id, holder) of
        # the last RESTART_HISTORY started: a request among them is never run again, whatever the Node says. Kept
        # beside the record (restarts.json, written once a restart is first asked for on this host); one that was under
        # way when this service stopped did not end.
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
        """Whether ``check(state)`` holds within ``seconds``."""
        until = time.monotonic() + seconds
        while time.monotonic() < until:
            if check(self.state()):
                return True
            sleep(0.1)
        return check(self.state())

    def release(self, sleep):
        """Waits up to RELEASE_SECONDS for the device layer to end the session of the Run the robot is taken from (its
        claim withheld). RLark's work goes on after that all the same (user 12-10): a session stuck being admitted
        held a robot whose driver could not start (s1u-313 12-10), and the repair waited on it for ever."""
        until = time.monotonic() + RELEASE_SECONDS
        while DEVICE_MARK in marks():
            if time.monotonic() >= until:
                print("%s the Run's session was not released within %d s: going on" % (
                    time.strftime("%F %T"), RELEASE_SECONDS), flush=True)
                return
            sleep(0.1)

    def lower(self, power_off, sleep):
        """The driver stopped and the arms let sink, then, when ``power_off``, the motors off; each step waited for up
        to SHUT_DOWN_SECONDS. What did not take, or "" (the vendor's service failing raises)."""
        if self.state()["driver"]:
            self.send("driver_off")
            if not self.wait(lambda s: not s["driver"], SHUT_DOWN_SECONDS, sleep):
                return "the driver still runs %d s after driver_off" % SHUT_DOWN_SECONDS
        if not self.wait(lambda s: s["driver_stop_wait_s"] == 0, SHUT_DOWN_SECONDS, sleep):
            return "the driver's stop has not settled"
        if power_off and self.state()["powered"]:
            self.send("power_off")
            if not self.wait(lambda s: not s["powered"], SHUT_DOWN_SECONDS, sleep):
                return "still powered %d s after power_off" % SHUT_DOWN_SECONDS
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
        under; under a held ``lease`` (maintenance()) the lower of it and the lease's. ``now`` is a monotonic time. At most one of the vendor's services is called; none while
        ``label`` is None (the Node was never read and nothing was kept)."""
        if label is None:
            self.waiting = "the Node has not been read: the desired state is not known"
            return
        if self.restarting():
            self.waiting = "restart %s: %s" % (self.restart["id"], self.restart["phase"])
            return
        if self.repairing:
            self.waiting = "repair: %s" % self.repairing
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
        state, self.waiting = self.state(), ""
        if not state["monitor"]:
            self.waiting = "the vendor's system monitor does not answer"
            return
        # What the robot is converged on now: its desired state, or less while a maintenance holds it.
        lowered = bool(lease) and lease.get("held") and DESIRED.index(lease["power"]) < DESIRED.index(desired)
        wanted, desired = desired, lease["power"] if lowered else desired
        if bool(lowered) != self.leased:
            self.leased = bool(lowered)
            self.mirror()
        with self.lock:
            down = ("driver_off" if state["driver"] and desired != "ready" else
                    "power_off" if state["powered"] and desired == "off" else None)
            # A held lease lowers the robot also when it was lowered to its desired state before and started at the
            # vendor's page since: left alone, it would keep the maintenance waiting for good.
            if desired != self.applied or (down and lease and lease.get("held")):
                # Lowered by a person or for a maintenance, whatever marks the robot in use, once the device layer has
                # released the Run's session (its claim withheld): the driver, then the motors.
                if down and DEVICE_MARK in marks():
                    self.waiting = "%s waits for the device layer to release the Run's session" % down
                    return
                if down == "power_off" and state["driver_stop_wait_s"] > 0:
                    self.waiting = "power_off waits: the arms sink for %.0f s after the driver's stop" % self.driver_stop_seconds
                    return
                if down and down == self.down[0] and now < self.down[1]:
                    self.waiting = "%s: asked for" % down
                    return
                if down:
                    print("%s %s: %s" % (time.strftime("%F %T"), down, "maintenance: %s" % lease["why"] if lowered else
                                         "the desired state is %s" % desired), flush=True)
                    self.send(down)
                    self.tried, self.down = None, (down, now + DOWN_RETRY_SECONDS)
                    return
                # What it comes back up from was asked for: bringing it up again is no recovery.
                self.keep(wanted, desired)
                self.converged = False
            up = ("power_on" if desired != "off" and not state["powered"] else
                  "driver_on" if desired == "ready" and not state["driver"] else None)
            if lease and lease["kind"]:
                self.waiting = "maintenance: %s" % lease["why"]
                return
            if up is None:
                self.converged, self.clock_wait_at = True, None
                self.steady_at = now if self.steady_at is None else self.steady_at
                if now - self.steady_at >= STEADY_SECONDS:
                    self.tried, self.past_limit = None, None
                return
            self.steady_at = None
            if lease is None:
                self.waiting = "the node tuner has not said yet whether this boot needs a maintenance"
                return
            if state["emergency_stop"] or state["errors"]:
                self.waiting = "emergency stop" if state["emergency_stop"] else "errors %s" % ",".join(state["errors"])
                return
            if up == "driver_on" and state["power_level"] not in (0, 1) or up == "power_on" and state["power_wait_s"] > 0:
                self.waiting = "the motors are not ready for %s yet" % up
                return
            if up == "driver_on" and self.process is not None:
                # It says nothing any more and its process lives on: the vendor starts no second one.
                self.waiting = "driver_off: the driver's process hangs"
                if self.down[0] != "driver_off" or now >= self.down[1]:
                    print("%s driver_off: the driver's process %d hangs" % (time.strftime("%F %T"), self.process), flush=True)
                    self.down = ("driver_off", now + DOWN_RETRY_SECONDS)
                    self.send("driver_off")
                return
            if up == "driver_on" and self.hardware_at is not None and self.hardware_at < self.gone_at + HEALTH_SECONDS:
                self.waiting = "driver_on: the hardware has not reported since the driver's end"
                return
            if up == "power_on" and not self.hardware_serves():
                self.waiting = "power_on: the vendor's hardware service is not there yet"
                return
            # The clock is jumped only while the driver is stopped: within a millisecond of the site's before the
            # driver starts (after a power cut above all), whoever holds the robot, rather than slewing under it.
            if up == "driver_on":
                clocked = json.loads(CLOCK_FILE.read_text()).get("state") if CLOCK_FILE.exists() else None
                self.clock_wait_at = now if self.clock_wait_at is None else self.clock_wait_at
                if clocked in CLOCK_SETTLING and now - self.clock_wait_at < CLOCK_WAIT_SECONDS:
                    self.waiting = "driver_on waits for the clock to lock to the site's (%s)" % (clocked or "not measured")
                    return
            if up != self.tried:  # the step before took: this one is a first attempt
                self.tried, self.pause, self.retry_at, self.attempts = up, RETRY_SECONDS[up], 0.0, 0
            if now < self.retry_at:
                # A driver that falls at once falls on the hardware's codes (12-03: motor undervoltage), only for a moment.
                self.waiting = "%s asked for; again %d s after it if it does not take%s" % (
                    up, self.pause / 2, "; last error codes %s" % ",".join(self.last_errors) if self.last_errors else "")
                return
            print("%s %s: the desired state is %s and the robot is %s" % (
                time.strftime("%F %T"), up, desired, self.summary()), flush=True)
            if self.converged:  # it was as desired and fell from it: a recovery, for people to read
                self.recovered = (self.recovered + [dict(at=time.time(), action=up, was=self.summary())])[-5:]
            self.send(up)
            self.retry_at, self.pause, self.attempts = now + self.pause, min(self.pause * 2, RETRY_LIMIT), self.attempts + 1


def tell_vendor(address, message, timeout):
    """One message to the vendor's control process; an exception unless it answers that it succeeded."""
    request = Request("http://%s:%d/msg" % address, data=json.dumps(message).encode(),
                      headers={"Content-Type": "application/json"})
    with urlopen(request, timeout=timeout) as response:
        answer = json.loads(response.read())
    if answer["suc"] is not True:
        raise RuntimeError("the vendor refused: %s" % answer.get("reason"))


class Feed:
    """What the vendor's control process publishes at 20 Hz, read on a thread of its own until it is closed: its
    ``source`` (None: not heard) and the ``frames`` (at, every joint, the arms' and the head's distance from HOME, each
    joint's in its TOLERANCE: under 1 is at home) of
    the last second without a gap, none while it does not read the joints."""

    def __init__(self, address):
        self.address, self.source, self.frames, self.closed = address, None, [], False
        threading.Thread(target=self.read, daemon=True).start()

    def read(self):
        while not self.closed:
            try:
                for text in self.messages():
                    if self.closed:
                        return
                    said = {message["msg_id"]: message["data"] for message in json.loads(text)}
                    parts = said["joint_position"]["pos"] if "joint_position" in said else []
                    arms = [part for part in parts if len(part) == 7]
                    reached = sum(arms + parts[-1:], [])
                    at, joints = time.monotonic(), sum(parts, [])
                    if len(reached) != len(HOME) or None in joints:  # no joints, or a joint not measured
                        self.frames = []
                    else:
                        kept = [frame for frame, after in zip(self.frames, self.frames[1:] + [(at,)]) if after[0] > at - 1.0]
                        self.frames = kept + [(at, joints, max(abs(a - b) / t for a, b, t in zip(reached, HOME, TOLERANCE)))]
                    self.source = said["control_source"]["source"] if "control_source" in said else None
            except (OSError, ValueError):  # not there, silent for 0.5 s, or it ended
                self.source, self.frames = None, []
                time.sleep(0.1)

    def messages(self):
        """The texts of its WebSocket: a server's frames are not masked, and these are whole."""
        with socket.create_connection(self.address, timeout=0.5) as connection:
            connection.sendall(b"GET /ws HTTP/1.1\r\nHost: control\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                               b"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: cmxhcmstczF1LXBvd2VyIQ==\r\n\r\n")
            stream = connection.makefile("rb")
            if b" 101 " not in stream.readline():
                raise OSError("no WebSocket")
            while stream.readline().strip():
                pass
            while True:
                kind, length = stream.read(2)  # a connection that ended has no two bytes: ValueError
                if length > 125:
                    length = int.from_bytes(stream.read(2 if length == 126 else 8), "big")
                text = stream.read(length)
                if kind & 15 == 1:
                    yield text

    def refusal(self):
        """Why the robot does not move by what is heard first, or ""."""
        until = time.monotonic() + 1.0
        while self.source is None and time.monotonic() < until:
            time.sleep(0.02)
        if self.source is None:
            return "control_unknown"
        if self.source not in ("WEB", "PC"):  # somebody drags, steers or teleoperates it
            return "control_source: %s" % self.source
        return "" if self.frames else "control_not_ready"

    def still(self, seconds):
        """Whether no joint moved during the last ``seconds``; None while the joints are not read."""
        frames = self.frames
        if not frames or time.monotonic() - frames[-1][0] > 0.5:
            return None
        since = frames[-1][0] - seconds
        recent = [joints for at, joints, _ in frames if at >= since]
        return frames[0][0] <= since and all(max(values) - min(values) < STILL_RADIANS for values in zip(*recent))


class Pose:
    """The home movement: one press starts it (check, start), ``serve`` watches it and stops it. Every time is this
    machine's monotonic clock."""

    def __init__(self, power, address):
        self.power, self.address = power, address
        power.pose = self
        self.roll_call = None
        self.lock = threading.Lock()  # one start at a time
        # A movement a process before this one started may still run: quiet and being stopped until serve says otherwise.
        self.moving, self.why, self.quiet_until = True, "service_restarted", time.monotonic() + QUIET_SECONDS
        self.lowering = False  # somebody lowered the robot: once its driver is gone its arms sink, left in peace
        self.wanted = threading.Event()  # a start for serve
        self.look = threading.Event()  # serve looks now: a start or a new press
        self.decided, self.rest = threading.Event(), threading.Event()  # pose_running is behind it; it lies still
        self.decided.set()
        self.report = None  # {phase, reason, at}
        self.operator_hold_id, self.operator_hold_deadline, self.operator_hold_revision = "", 0.0, 0
        self.operator_hold_report = None
        self.desired, self.state_name, self.auto = "", "", False
        self.label, self.released, self.waiting = "", "", ""  # the desired pose's value, what took it over, why not home
        self.retry_after = 0.0
        self.commanded = False  # pose_running was sent for the movement under way
        self.started_for = None  # the press the movement under way was started for
        # A person's press takes the robot from its Run for the movement (Power.mirror); the desired pose's value it
        # did so for, once: after it a Run takes the robot over again (released).
        self.taking, self.taken_for = False, None

    def refusal(self, take=False):
        """Why the robot may not be moved home now, or "". A Run's claim or use refuses it unless the movement takes
        the robot (``take``, a person's press)."""
        state, lease = self.power.state(), maintenance()
        take = take or self.taking
        if not state["monitor"]:
            return "vendor_monitor_down"
        if self.power.desired != "ready":
            return "desired"
        if state["emergency_stop"]:
            return "estop"
        if state["errors"]:
            return "fault: %s" % ",".join(state["errors"])
        if not state["powered"]:
            return "not_powered"
        if not state["driver"]:
            return "driver_not_running"
        if any(code.startswith("15") and code[3] == "1" for code in self.power.codes):
            return "teleoperation"
        if self.power.restarting():
            return "restarting"
        if self.power.repairing not in ("", "limit"):  # the limit step moves the robot home itself
            return "repairing"
        if not take and CLAIM_FILE.exists():
            return "claimed"
        if not take and in_use():
            return "in_use"
        return "maintenance: %s" % lease["why"] if lease and lease["kind"] else ""

    def unwanted(self):
        """Why the movement under way must not go on, or ""."""
        now = time.monotonic()
        if self.operator_hold_id and now >= self.operator_hold_deadline:
            return "operator_hold_expired"
        return self.why if now < self.quiet_until else self.refusal()

    def busy(self, roll_call=False, take=False):
        if not roll_call and self.roll_call and self.roll_call.active():
            return "roll_call_busy"
        return "moving" if self.moving else "just_stopped" if time.monotonic() < self.quiet_until else self.refusal(take)

    def check(self, take=False):
        """(HTTP status, body): a permit to start, for PERMIT_SECONDS."""
        refused = self.busy(take=take)
        if not refused:
            feed = Feed(self.address)
            refused = feed.refusal()
            feed.closed = True
        if refused:
            return 409, dict(reason=refused, state=self.power.state())
        return 200, dict(before=time.monotonic() + PERMIT_SECONDS)

    def start(self, before, hold_id="", hold_deadline=0.0, hold_revision=0, *, roll_call=False, take=False):
        with self.lock:
            refused = self.busy(roll_call, take) or ("" if time.monotonic() < before else "expired")
            if refused:
                return 409, dict(reason=refused, state=self.power.state())
            if hold_id and time.monotonic() >= hold_deadline:
                return 409, dict(reason="operator_hold_expired")
            self.operator_hold_id, self.operator_hold_deadline, self.operator_hold_revision = hold_id, hold_deadline, hold_revision
            self.moving, self.lowering, self.state_name, self.commanded = True, False, "moving", False
            self.started_for = self.label
            if take:
                self.taking, self.taken_for = True, self.label
                self.power.mirror()
            self.decided.clear()
            self.rest.clear()
            self.tell("moving", "")
            self.wanted.set()
            self.look.set()
        return 202, dict(moving=True)

    def stop(self, why="stop", cancel_roll_call=True):
        """Takes no lock, so that nothing holds it up: whether the vendor took the pose_stop, or none was needed."""
        if cancel_roll_call and self.roll_call:
            self.roll_call.interrupt(why)
        self.why, self.quiet_until = why, time.monotonic() + QUIET_SECONDS
        return not self.moving or self.vendor("pose_stop")

    def halt(self, why):
        """Stops before something else does with the robot what it does, whatever became of the stop."""
        if self.roll_call:
            self.roll_call.interrupt(why)
        with self.lock:  # a start that was accepted is seen here
            moving = self.moving
        if moving:
            self.stop(why)
            if not (self.decided.wait(2.5) and self.rest.wait(1.0)):
                print("%s the home movement is not known to have stopped before %s" % (time.strftime("%F %T"), why),
                      flush=True)

    def terminate(self):
        """The process ends: a movement is stopped as by the button (settle), which is waited for."""
        self.stop("service_restarted")
        until = time.monotonic() + QUIET_SECONDS + 2.0
        while (self.moving or self.roll_call and self.roll_call.active()) and time.monotonic() < until:
            time.sleep(0.05)

    def vendor(self, message, **data):
        try:
            tell_vendor(self.address, dict(msg_id=message, data=data), 1.0)
            return True
        except Exception as error:
            print("%s %s failed: %s" % (time.strftime("%F %T"), message, error), flush=True)
            return False

    def tell(self, phase, reason):
        self.report = dict(phase=phase, reason=reason, at=time.time())
        if self.operator_hold_id:
            self.operator_hold_report = dict(self.report, request_id=self.operator_hold_id)
        self.power.changed.set()
        print("%s home: %s %s" % (time.strftime("%F %T"), phase, reason), flush=True)

    def serve(self):
        """Whatever moved when this process started is stopped, then one movement after another, the pose looked at
        between them (here, not on the convergence's thread: a look waits up to a second for the vendor)."""
        feed = Feed(self.address)
        self.settle(feed, "stopped", "service_restarted")
        while True:
            away = self.desired == "home" and self.state_name != "home"
            self.look.wait(POSE_AWAY_SECONDS if away else POSE_CHECK_SECONDS)
            self.look.clear()
            if self.wanted.is_set():
                self.wanted.clear()
                self.run()
            else:
                published = self.state_name, self.waiting
                self.reconcile()
                if (self.state_name, self.waiting) != published:  # on the Node at once, as tell() does
                    self.power.changed.set()

    def run(self):
        feed = Feed(self.address)
        refused = self.prepare(feed)
        if refused:  # nothing was started
            return self.end(feed, "stopped", refused)
        phase, reason = self.move(feed)
        self.decided.set()
        if phase == "arrived":  # no pose_stop: the vendor restarts its robot after one
            return self.end(feed, phase, reason)
        self.settle(feed, phase, reason)

    def end(self, feed, phase, reason):
        feed.closed = True
        self.tell(phase, reason)
        self.auto = False
        if phase == "arrived":
            self.state_name, self.waiting = "home", ""
        elif self.desired == "home":
            # A movement that did not get there, or a live SDK program that keeps the control, waits
            # POSE_RETRY_SECONDS; one stopped before it set off POSE_CHECK_SECONDS. A press made meanwhile does not.
            self.state_name, self.waiting = "away" if self.commanded else "waiting", reason or phase
            pause = POSE_RETRY_SECONDS if self.commanded or reason == "control_not_taken" else POSE_CHECK_SECONDS
            self.retry_after = 0.0 if self.label != self.started_for else time.monotonic() + pause
        self.decided.set()
        self.rest.set()
        self.operator_hold_id, self.operator_hold_deadline, self.operator_hold_revision = "", 0.0, 0
        if self.taking:  # the Run gets its robot back
            self.taking = False
            self.power.mirror()
        self.moving = False  # last: from here on another start clears them

    def want(self, label):
        """The desired pose as the Node says: "home.<when>" (each press a new value), or any. A movement this service
        started for it stops once it is no longer wanted; a new value takes a released robot up again."""
        self.desired = "home" if label.split(".")[0] == "home" else ""
        if label != self.label:
            self.label, self.released = label, ""
            if self.desired:  # a new press: looked at now, not held behind an earlier failure's retry
                self.retry_after = 0.0
                self.look.set()
        if not self.desired and self.moving and self.auto:
            self.stop("desired_pose_cleared")

    def reconcile(self):
        """The robot moved home when it is wanted there, idle and ready; otherwise pose-state says where it is and
        ``waiting`` why: waiting (it may not be moved now), away (a movement did not get it there; tried again after
        POSE_RETRY_SECONDS or at a new press) or released (taken over: RELEASES)."""
        if self.desired != "home":
            self.state_name = self.waiting = ""
            return
        if self.released:
            return
        take = self.taken_for != self.label  # a new press takes the robot from its Run, once
        refused = self.busy(take=take)
        if refused in ("moving", "just_stopped") or (not refused and time.monotonic() < self.retry_after):
            return
        if not refused:
            feed = Feed(self.address)
            refused = feed.refusal()
            frames = list(feed.frames)
            feed.closed = True
            if not refused and not frames:
                refused = "joints_not_read"
        if refused.split(":")[0] in RELEASES:
            self.released, self.state_name, self.waiting = refused, "released", refused
            print("%s home: released, %s" % (time.strftime("%F %T"), refused), flush=True)
        elif refused:
            self.state_name, self.waiting = "waiting", refused
        elif frames[-1][2] < 1.0:
            self.state_name, self.waiting, self.taken_for = "home", "", self.label
        else:
            self.auto = True
            status, answer = self.start(time.monotonic() + PERMIT_SECONDS, take=take)
            if status != 202:  # nothing was sent: looked at again next time
                self.auto = False
                self.state_name, self.waiting = "waiting", answer["reason"]

    def prepare(self, feed):
        """The vendor's page holds the control of the robot, taken from a finished SDK program if need be (a movement
        that takes the robot first waits for the device layer to release the Run's session); why not, or ""."""
        until = time.monotonic() + RELEASE_SECONDS
        while self.taking and DEVICE_MARK in marks() and time.monotonic() < until:  # then on all the same
            if self.unwanted():
                return self.unwanted()
            time.sleep(0.1)
        refused = feed.refusal() or self.unwanted()
        if refused or feed.source == "WEB":
            return refused
        if not self.vendor("set_control_source", source="WEB"):
            return "vendor_failed"
        until = time.monotonic() + 1.0
        while feed.source != "WEB" and time.monotonic() < until:
            time.sleep(0.02)
        if feed.source != "WEB" or not feed.frames:
            return "control_not_taken"
        return self.unwanted()

    def move(self, feed):
        """(phase, reason) of the movement, the vendor sent pose_running."""
        began, first, moved = time.monotonic(), feed.frames, False
        if not first:
            return "stopped", "joints_lost"
        refused = self.unwanted()
        if refused:
            return "stopped", refused
        self.commanded = True
        if not self.vendor("pose_running", pose="home_pose"):  # it may have reached the robot all the same
            return "failed", "vendor_failed"
        self.decided.set()
        while True:
            time.sleep(0.05)
            refused, frames, still = self.unwanted(), feed.frames, feed.still(0.5)
            if refused:
                return "stopped", refused
            if still is None or not frames:
                return "stopped", "joints_lost"
            if feed.source != "WEB":
                return "stopped", "control_lost"
            _, joints, away = frames[-1]
            moved = moved or max(abs(a - b) for a, b in zip(joints, first[-1][1])) > MOVED_RADIANS
            lasted = time.monotonic() - began
            if (moved or lasted >= UNMOVED_SECONDS) and away < 1 and still:
                return "arrived", ""
            if lasted >= MOVE_SECONDS:
                return "failed", "not_arrived"

    def settle(self, feed, phase, reason):
        """pose_stop again and again until QUIET_SECONDS after the last stop and after the first one the vendor took (a
        blocked vendor runs pose_running late, and its check begins then); then it has ended once the robot is known to
        lie still, and until then it is not_stopped, a further stop does the same again and nothing starts. One that is
        lowered moves no more once its driver or power is gone: its arms only sink. A movement under another control
        source than the page's is its Run's or person's."""
        self.tell("stopping", reason)
        self.quiet_until, taken = max(self.quiet_until, time.monotonic() + QUIET_SECONDS), False
        while True:
            now, state = time.monotonic(), self.power.state()
            if self.lowering and state["monitor"] and not (state["powered"] and state["driver"]):
                break
            if now < self.quiet_until or not taken:
                if self.vendor("pose_stop") and not taken:
                    taken, self.quiet_until = True, max(self.quiet_until, time.monotonic() + QUIET_SECONDS)
            if now >= self.quiet_until + TAKEN_BACK_SECONDS:
                driver = any(code.startswith("13") for code in self.power.codes)  # as last heard
                still = feed.still(1.0)
                if not driver and still is not False or feed.source not in (None, "WEB") or taken and still:
                    break
                if self.report["phase"] != "failed":
                    self.tell("failed", "not_stopped")
            if feed.still(0.3):
                self.rest.set()
            else:
                self.rest.clear()
            time.sleep(STOP_PERIOD)
        self.end(feed, phase, reason)


class Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True


def current_station_node_uid():
    with node("/" + os.environ["NODE_NAME"], timeout=3) as reply:
        metadata = json.load(reply)["metadata"]
    if metadata.get("deletionTimestamp"):
        return None
    return metadata["uid"]


def handler(power, pose, read_station_uid=current_station_node_uid):
    class Handler(BaseHTTPRequestHandler):
        def reply(self, status, body):
            data = json.dumps(body).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self):
            if self.path != "/power":
                return self.reply(404, dict(detail="no such path"))
            labels, annotations = power.node.get("labels", {}), power.node.get("annotations", {})
            mark = annotations.get(STATION_MARK)
            calling = annotations.get(CALL) == "true" or bool(power.repair and power.repair.calling())
            self.reply(200, dict(power.state(), restart=power.restart, desired=power.desired, waiting=power.waiting,
                                 station=labels.get(STATION), station_mark=json.loads(mark) if mark else None,
                                 # The label CALL_MUTE silences every call, manual and the repair's: the red lamp alone.
                                 calling=calling, call_voice=calling and labels.get(CALL_MUTE) != "true",
                                 call_reason=power.repair.now["cause"] if power.repair and power.repair.calling() else ""))

        def do_POST(self):
            if self.path not in ("/power", "/pose", "/station/pose"):
                return self.reply(404, dict(detail="no such path"))
            if self.path == "/station/pose":
                try:
                    size = int(self.headers.get("Content-Length", "0"))
                    if not 0 < size <= 4096:
                        return self.reply(400, dict(detail="invalid request body size"))
                    body = json.loads(self.rfile.read(size))
                except (ValueError, OSError):
                    return self.reply(400, dict(detail="invalid JSON body"))
                if not isinstance(body, dict) or not isinstance(body.get("node_uid"), str) or not body["node_uid"]:
                    return self.reply(400, dict(detail="node_uid required"))
                try:
                    live_uid = read_station_uid()
                except (OSError, ValueError, KeyError, TypeError, HTTPException):
                    return self.reply(503, dict(detail="current node identity unavailable"))
                if live_uid != body["node_uid"]:
                    return self.reply(409, dict(detail="node instance changed"))
                return self.do_pose(body)
            body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))) or b"{}")
            if self.path == "/pose":
                return self.do_pose(body)
            if body.get("action") not in (*SERVICES, "bring_up", "shut_down"):
                return self.reply(400, dict(detail="unsupported action"))
            status, answer = power.act(body["action"], bool(body.get("force")), str(body.get("reason") or ""))
            # Every press and what became of it; who pressed is RLark's record (the header it sets).
            print("%s %s force=%s reason=%r by %s: %s %s" % (
                time.strftime("%F %T"), body["action"], bool(body.get("force")), body.get("reason") or "",
                self.headers.get("X-Remote-User", "?"), status, answer.get("reason") or answer.get("detail") or "sent"),
                flush=True)
            self.reply(status, answer)

        def do_pose(self, body):
            action, before = body.get("action"), body.get("before")
            if action in ("roll_call", "roll_call_check", "roll_call_status", "roll_call_stop"):
                if not pose.roll_call:
                    return self.reply(409, dict(reason="roll_call_unavailable"))
                try:
                    return self.reply(*pose.roll_call.request(body))
                except sqlite3.Error as error:
                    print("roll call could not read or persist its state: %s" % error, flush=True)
                    return self.reply(503, dict(reason="roll_call_storage_unavailable"))
            if action not in ("check", "start", "stop") or action == "start" and not isinstance(before, (int, float)):
                return self.reply(400, dict(detail="action must be check, start (with the check's before) or stop"))
            if action == "check":
                status, answer = pose.check(take=True)
            elif action == "start":
                status, answer = pose.start(before, take=True)
            else:
                moving = pose.moving
                if not pose.stop():
                    status, answer = 503, dict(detail="the vendor did not take pose_stop")
                elif pose.roll_call and pose.roll_call.active():
                    status, answer = 503, dict(reason="roll_call_stop_unconfirmed")
                else:
                    status, answer = 200, dict(moving=moving)
            if action != "check" or status != 200:
                print("%s pose %s by %s: %s %s" % (
                    time.strftime("%F %T"), action, self.headers.get("X-Remote-User", "?"), status,
                    answer.get("reason") or answer.get("detail") or ""), flush=True)
            self.reply(status, answer)

        def address_string(self):
            return "unix"

        def log_message(self, *arguments):
            pass

    return Handler


def api_server():
    """host:port of the API server as this robot's kubelet reaches it (the node tuner writes it): the cluster's
    service address answers only once kube-proxy runs again after kubelet started (a takeover), this one at once."""
    try:
        return open("/host/api-server").read().strip()
    except OSError:
        return "%s:%s" % (os.environ["KUBERNETES_SERVICE_HOST"], os.environ["KUBERNETES_SERVICE_PORT"])


def node(query, patch=None, timeout=10):
    """The API server's reply on nodes (``query`` follows /api/v1/nodes) with the Pod's service account; ``patch``:
    labels and annotations to set on the Node named."""
    request = Request(
        "https://%s/api/v1/nodes%s" % (api_server(), query),
        data=None if patch is None else json.dumps(dict(metadata=patch)).encode(), method="PATCH" if patch else "GET",
        headers={"Authorization": "Bearer " + open(ACCOUNT + "/token").read(), "Content-Type": "application/merge-patch+json"})
    return urlopen(request, context=ssl.create_default_context(cafile=ACCOUNT + "/ca.crt"), timeout=timeout)


def event(reason, message, kind):
    """An Event on this robot's Node (the Pod's service account, as the camera service's), and the log line."""
    name = os.environ["NODE_NAME"]
    print("%s %s: %s" % (time.strftime("%F %T"), reason, message), flush=True)
    at = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    body = dict(metadata=dict(generateName="s1u-power-"), type=kind, reason=reason, message="%s: %s" % (name, message[:1000]),
                involvedObject=dict(kind="Node", name=name), source=dict(component="s1u-power"),
                firstTimestamp=at, lastTimestamp=at, count=1)
    request = Request("https://%s/api/v1/namespaces/default/events" % api_server(), data=json.dumps(body).encode(),
        method="POST", headers={"Authorization": "Bearer " + open(ACCOUNT + "/token").read(),
                                "Content-Type": "application/json"})
    try:
        urlopen(request, context=ssl.create_default_context(cafile=ACCOUNT + "/ca.crt"), timeout=10).close()
    except OSError as error:
        print("the Event is not written: %s" % error, flush=True)


def repair_refusal(power):
    """Why the repair pipeline may not touch the robot now, or ""."""
    state, lease = power.state(), maintenance()
    return ("the vendor's system monitor does not answer" if not state["monitor"] else
            "emergency stop" if state["emergency_stop"] else
            "the node tuner has not spoken since the boot" if lease is None else
            "maintenance: %s" % lease["why"] if lease["kind"] else
            "restart %s under way" % power.restart["id"] if power.restarting() else "")


def vital(target, *args):
    """``target`` on a thread of its own whose end, for whatever reason, ends the process: kubelet then starts the
    container again, instead of the claim file or the desired state staying as they were with nothing following them."""
    def run():
        try:
            target(*args)
        except BaseException:
            traceback.print_exc()
        finally:
            # Python 3.8 (ROS noetic) buffers stderr to a pipe, and os._exit drops the buffer: say it first.
            print("%s vital thread %s ended" % (time.strftime("%F %T"), getattr(target, "__qualname__", target)),
                  flush=True)
            sys.stderr.flush()
            os._exit(1)
    threading.Thread(target=run, daemon=True).start()


def again(target, *args):
    """``target`` on a thread of its own whose end starts this program anew, in its own container at once."""
    def run():
        target(*args)
        os.execv(sys.executable, [sys.executable, *sys.argv])
    threading.Thread(target=run, daemon=True).start()


def watch_master(uri, caller):
    """Until the ROS master this program subscribed at is another one (it restarted): the subscriptions are gone with
    the old master, and rospy does not subscribe again at a new one."""
    first = None
    while True:
        try:
            pid = ServerProxy(uri).getPid(caller)[2]
        except OSError:  # the master is down
            pid = first
        first = first or pid
        if pid != first:
            print("the ROS master at %s restarted (process %s, was %s)" % (uri, pid, first), flush=True)
            return
        time.sleep(LOOK_SECONDS)


def operator_value(labels, uid, kind, allowed):
    key = OPERATOR_PREFIX + kind
    if not uid or labels.get(key + "-uid") != uid:
        return "", 0
    value = labels.get(key, "")
    action, _, at = value.partition(".")
    if action not in allowed or not at.isdecimal() or len(at) > 14:
        return "", 0
    timestamp = int(at)
    if timestamp > (time.time() + 5) * 1000:
        return "", 0
    return value, timestamp


def operator_power(labels, uid, legacy):
    value, timestamp = operator_value(labels, uid, "power", DESIRED)
    _, _, old_timestamp = (legacy or "").partition(".")  # None: a fresh robot whose Node was not read yet
    old = int(old_timestamp) if old_timestamp.isdecimal() and len(old_timestamp) <= 14 else 0
    return value if timestamp > old else legacy


def operator_target(metadata, uid):
    labels = metadata.get("labels", {})
    return (uid and metadata.get("uid") == uid and not metadata.get("deletionTimestamp")
            and labels.get("rlark.io/robot-model") == "s1u" and labels.get("rlark.io/robot-holder") != "vendor")


def check_operator_power(seen, uid, legacy):
    desired = operator_power(seen.get("labels", {}), uid, legacy)
    if desired == legacy:
        return legacy
    with node("/" + os.environ["NODE_NAME"], timeout=3) as reply:
        metadata = json.load(reply)["metadata"]
    if not operator_target(metadata, uid):
        return None
    labels = metadata["labels"]
    current = operator_power(labels, uid, labels.get(WANTED, ""))
    return desired if current == desired else None


def held_pose(labels, uid):
    label = OPERATOR_PREFIX + "hold"
    request, _, times = labels.get(label, "").partition(".")
    revision, _, deadline = times.partition(".")
    if (not uid or labels.get(label + "-uid") != uid or not request or len(request) > 32
            or len(revision) != 13 or not revision.isdecimal()
            or not deadline.isdecimal() or len(deadline) not in (1, 13)):
        return "", 0, 0
    return request, int(revision), int(deadline)


def operator_hold(pose, uid, seen):
    request, revision, until = held_pose(seen.get("labels", {}), uid)
    now = time.monotonic()
    remaining = until / 1000 - time.time()
    if pose.operator_hold_id:
        if not operator_target(seen, uid) or now >= pose.operator_hold_deadline:
            pose.operator_hold_deadline = 0
        elif revision > pose.operator_hold_revision:
            # A cached observation or a reordered watch event must never reset
            # the monotonic deadline, even if the wall clock moves backwards.
            pose.operator_hold_revision = revision
            pose.operator_hold_deadline = (now + min(3.0, remaining)
                                           if request == pose.operator_hold_id and 0 < remaining <= 3.1 else 0)
        return
    if (not request or not 0 < remaining <= 3.1 or not operator_target(seen, uid)
            or seen.get("annotations", {}).get(OPERATOR_HOLD_HANDLED) == "hold-" + request):
        return
    path = "/" + os.environ["NODE_NAME"]
    with node(path, timeout=1) as reply:
        metadata = json.load(reply)["metadata"]
    current, revision, deadline = held_pose(metadata.get("labels", {}), uid)
    remaining = deadline / 1000 - time.time()
    if (not operator_target(metadata, uid) or current != request or not 0 < remaining <= 3.1
            or metadata.get("annotations", {}).get(OPERATOR_HOLD_HANDLED) == "hold-" + request):
        return
    node(path, dict(uid=uid, resourceVersion=metadata["resourceVersion"],
                    annotations={OPERATOR_HOLD_HANDLED: "hold-" + request}), timeout=1).close()
    status, permit = pose.check(take=True)
    if status == 200:
        remaining = min(3.0, deadline / 1000 - time.time())
        status, permit = pose.start(permit["before"], request, time.monotonic() + remaining, revision, take=True)
    if status != 202:
        pose.operator_hold_report = dict(request_id=request, phase="refused", reason=permit.get("reason", "unknown"), at=time.time())


def operator_pose(pose, uid, seen):
    value, at = operator_value(seen.get("labels", {}), uid, "pose", ("stop",))
    if not value or time.time() * 1000 - at > 45000 or seen.get("annotations", {}).get(OPERATOR_POSE_HANDLED) == value:
        return
    path = "/" + os.environ["NODE_NAME"]
    with node(path, timeout=3) as reply:
        metadata = json.load(reply)["metadata"]
    annotations = metadata.get("annotations", {})
    current, _ = operator_value(metadata.get("labels", {}), metadata.get("uid"), "pose", ("stop",))
    if not operator_target(metadata, uid) or current != value or annotations.get(OPERATOR_POSE_HANDLED) == value:
        return
    # A conditional marker is recorded before the one-shot begins. A lost
    # reply must not start an untracked movement or replay a previous one.
    node(path, dict(resourceVersion=metadata["resourceVersion"], uid=uid,
                    annotations={OPERATOR_POSE_HANDLED: value}), timeout=3).close()
    pose.stop()


def watch(power):
    """This robot's Node as the API server tells each change of it (a watch of this one Node, as kubelet's own): its
    labels into ``power.node``, and the Run that holds the robot (the label CLAIM) into CLAIM_FILE for whatever drives
    the robot, within a moment of the change (Power.mirror); ``power.changed`` is set at each. Each watch starts with
    the Node as it is and ends after 30 s (a connection cut without a word is found within 35 s); one that fails is tried again after 0.5 s, then twice as long up to 5 s
    (right after a takeover the Node's network comes a few seconds after this program, and a desired state set then
    waited 5 s more). While the API server is away both stay as last read: a claim ends at RLark, not here."""
    seen, changed, pause = power.node, power.changed, WATCH_RETRY_SECONDS
    while True:
        try:
            with node("?watch=true&fieldSelector=metadata.name%%3D%s&timeoutSeconds=30" % os.environ["NODE_NAME"],
                      timeout=35) as events:
                for line in events:
                    pause = WATCH_RETRY_SECONDS
                    event = json.loads(line)
                    if event["type"] == "DELETED":
                        seen.pop("operator_node", None)
                        seen.pop("uid", None)
                        changed.set()
                        continue
                    if event["type"] not in ("ADDED", "MODIFIED"):
                        continue
                    metadata = event["object"]["metadata"]
                    seen["labels"] = metadata.get("labels", {})
                    seen["annotations"] = metadata.get("annotations", {})
                    if metadata.get("uid") and not metadata.get("deletionTimestamp"):
                        seen["operator_node"] = metadata
                        seen["uid"] = metadata["uid"]
                    else:
                        seen.pop("operator_node", None)
                        seen.pop("uid", None)
                    power.mirror()
                    changed.set()
        except (OSError, ValueError, HTTPException) as error:  # IncompleteRead: the stream cut in the middle
            print("the Node is not watched, its claim and desired state stay as last read: %s" % error, flush=True)
            time.sleep(pause)
            pause = min(pause * 2, 5.0)


def follow(power):
    """At every change, and every LOOK_SECONDS: a restart asked for at RLark started, the desired state from the Node
    as last watched (the last one seen while the API server is away), one step towards it, and what the robot is, why
    it is not converging and the restart's progress reported when they change (tell)."""
    seen, report, reported = power.node, [None], threading.Event()
    was_called = False
    vital(watch, power)
    vital(tell, power, report, reported)
    while True:
        label = seen["labels"].get(WANTED, "") if "labels" in seen else power.label
        operator_node = seen.get("operator_node", {})
        operator_uid = operator_node.get("uid")
        try:
            label = check_operator_power(operator_node, operator_uid, label)
        except (OSError, ValueError, KeyError, HTTPException) as error:
            print("cannot verify operator power: %s" % error, flush=True)
            label = None
        if "annotations" in seen and RESTART in seen["annotations"]:
            power.restart_step(json.loads(seen["annotations"][RESTART]))
        try:
            if label is not None:
                power.converge(label, time.monotonic(), maintenance())
            pause = LOOK_SECONDS
        except Exception as error:  # the vendor's service is gone or failed: said, and tried again
            power.waiting, pause = "vendor service failed: %s" % error, SERVICE_SECONDS
        if power.repair and "labels" in seen:
            # The call button pressed off at RLark ends the pipeline's call too.
            called = seen["annotations"].get(CALL) == "true"
            if was_called and not called:
                power.repair.acknowledge()
            was_called = called
            power.repair.tick(seen["labels"], seen["annotations"])
        if power.pose and "labels" in seen:
            power.pose.want(seen["labels"].get(WANTED_POSE, ""))
            try:
                operator_pose(power.pose, operator_uid, operator_node)
                operator_hold(power.pose, operator_uid, operator_node)
            except (OSError, ValueError, KeyError, HTTPException) as error:
                print("cannot verify operator pose: %s" % error, flush=True)
        state, summary = power.state(), power.summary()
        operator_labels = operator_node.get("labels", {})
        active, _ = operator_value(operator_labels, operator_uid, "power", DESIRED)
        power_applied = active if active and label == active and summary == active.partition(".")[0] else ""
        stop_seen = operator_node.get("annotations", {}).get(OPERATOR_POSE_HANDLED, "")
        stop_applied = stop_seen if power.pose and not power.pose.moving and stop_seen.startswith("stop.") else ""
        pose_state = power.pose.state_name if power.pose else ""
        now = (summary, power.desired, json.dumps(dict(
            desired=power.desired, used_by_a_run=power.used is not None, state=summary, waiting=power.waiting,
            recovered=power.recovered, errors=state["errors"] if summary == "fault" else [], warnings=state["warnings"], restart=power.restart, pose=power.pose and power.pose.report,
            pose_waiting=power.pose and power.pose.waiting,
            roll_call=power.pose and power.pose.roll_call and power.pose.roll_call.snapshot())),
            power.repair and json.dumps(power.repair.report(), ensure_ascii=False),
            pose_state, operator_uid, power.pose and power.pose.operator_hold_report, power_applied, stop_applied)
        if now != report[0]:
            if report[0] is None or summary != report[0][0]:
                # Which of the vendor's codes made the state what it is: a fault or an emergency stop names them.
                print("%s state %s%s" % (time.strftime("%F %T"), summary, " (codes %s)" % ",".join(state["errors"]) if state["errors"] else ""),
                      flush=True)
            report[0] = now
            reported.set()
        power.changed.wait(pause)
        power.changed.clear()


def tell(power, report, reported):
    """The ``report`` on the Node when it changes (``reported``): on a thread of its own, so that a slow API server
    holds no step of the robot's up."""
    published, pause = None, WATCH_RETRY_SECONDS
    while True:
        reported.wait()
        reported.clear()
        now = report[0]
        if now != published:
            annotations = {ANNOTATION: now[2]}
            if power.restart:  # never written empty: a restart is not forgotten at the Node either
                annotations[RESTARTED] = json.dumps(power.restart)
            labels = {STATE: now[0], IN_FORCE: now[1], POSE_STATE: now[4] or None}
            if len(now) > 5 and now[5]:
                labels[OPERATOR_READY] = now[5]
                labels[OPERATOR_HOLD_READY] = now[5]
            if len(now) > 6 and now[6]:
                annotations[OPERATOR_HOLD_REPORT] = json.dumps(now[6])
            if len(now) > 8:
                if now[7]:
                    annotations["station.rlark.io/operator-power-applied"] = now[7]
                if now[8]:
                    annotations["station.rlark.io/operator-stop-applied"] = now[8]
            if now[3]:
                annotations[repair.ANNOTATION], labels[repair.STATE] = now[3], json.loads(now[3])["phase"]
            try:
                node("/" + os.environ["NODE_NAME"], dict(labels=labels, annotations=annotations)).close()
                published, pause = now, WATCH_RETRY_SECONDS
            except OSError as error:
                print("the Node is not written: %s" % error, flush=True)
                time.sleep(pause)  # as the watch: soon after a takeover, less often while the API server stays away
                pause = min(pause * 2, 5.0)
                reported.set()


def driver_process(master, caller="/s1u_power"):
    """The process of the driver's node now (the publisher of DRIVER_TOPIC), or None: none, or one that is gone."""
    published = dict(master.getSystemState(caller)[2][0])
    for name in published.get(DRIVER_TOPIC, []):
        try:
            return ServerProxy(master.lookupNode(caller, name)[2]).getPid(caller)[2]
        except OSError:  # a registration its process left behind
            continue
    return None


def watch_driver(power, process):
    """Tells ``power`` the end of the driver's process the moment it ends: ``process()`` is its process now or None."""
    system_call = ctypes.CDLL(None, use_errno=True).syscall
    while True:
        try:
            found = process() if power.state()["driver"] else None
        except Exception:  # the master is not there, or answers something else
            found = None
        descriptor = system_call(PIDFD_OPEN, found, 0) if found else -1
        if descriptor < 0:
            time.sleep(LOOK_SECONDS)
            continue
        power.process = found
        ended = select.poll()
        ended.register(descriptor, select.POLLIN)
        ended.poll()
        os.close(descriptor)
        power.ended()
        print("%s the driver's process %d ended" % (time.strftime("%F %T"), found), flush=True)


def main():
    lines = (line.split("=", 1) for line in open(os.environ["S1U_NODE_PROFILE"]).read().splitlines()
             if "=" in line and line[0] != "#")
    profile = {key: value.strip('"') for key, value in lines}
    # Off the SDK core and the device layer's CPUs, which kubelet's pool for Pods holds too (device_pod.yaml): the
    # device layer's VR and recording threads keep them to themselves.
    os.sched_setaffinity(0, {cpu for part in profile["S1U_KUBERNETES_CPUS"].split(",")
                             for cpu in range(int(part.split("-")[0]), int(part.split("-")[-1]) + 1)})
    os.environ.update(ROS_MASTER_URI="http://%s:11311" % profile["S1U_ROS_IP_ADDRESS"], ROS_IP=profile["S1U_ROS_IP_ADDRESS"])
    import rospy
    from std_msgs.msg import Int32MultiArray, String
    from std_srvs.srv import SetBool

    def call(name, value):
        rospy.wait_for_service(name, timeout=2.0)
        reply = rospy.ServiceProxy(name, SetBool)(value)
        return reply.success, reply.message

    record = Path(os.environ["S1U_POWER_STATE"])
    record.parent.mkdir(parents=True, exist_ok=True)
    master = ServerProxy(os.environ["ROS_MASTER_URI"])
    power = Power(call, record, float(profile["S1U_DRIVER_STOP_SECONDS"]),
                  lambda: master.lookupService("/s1u_power", HARDWARE_SERVICE)[0] == 1)
    def restart_cameras():
        with camera_switching():
            call(repair.CAMERA_SERVICE, False)  # a driver that does not run has nothing to stop: only the start must succeed
            time.sleep(2.0)
            success, message = call(repair.CAMERA_SERVICE, True)
        if not success:
            raise RuntimeError(message)

    # Events on threads of their own: the pipeline looks on the convergence's, which a slow API server must not hold.
    power.repair = repair.Repair(
        power, restart_cameras, lambda *told: threading.Thread(target=event, args=told, daemon=True).start(),
        lambda: repair_refusal(power), record.with_name("repair.json"), record.with_name("repairs.jsonl"))
    # The socket first: with the robot's master down the state says so (monitor false), it is not missing.
    path = Path(os.environ["S1U_SERVICE_SOCKET"])
    path.parent.mkdir(parents=True, exist_ok=True)
    path.unlink(missing_ok=True)
    pose = Pose(power, (profile["S1U_ROS_IP_ADDRESS"], CONTROL_PORT))
    try:
        pose.roll_call = RollCall(pose, record.with_name("roll-call.db"), RollCallAdapter())
    except sqlite3.Error as error:
        print("roll call unavailable: %s" % error, flush=True)
    signal.signal(signal.SIGTERM, lambda *_: (pose.terminate(), os._exit(0)))
    vital(pose.serve)
    if pose.roll_call:
        vital(pose.roll_call.serve)
    server = Server(str(path), handler(power, pose))
    os.chmod(path, 0o600)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    rospy.init_node("s1u_power", disable_signals=True)  # waits for the master
    rospy.Subscriber(TOPIC, String, lambda message: power.receive(message.data), queue_size=1)
    rospy.Subscriber(HARDWARE_TOPIC, Int32MultiArray, lambda message: power.hardware(message.data), queue_size=1)
    vital(follow, power)
    again(watch_master, os.environ["ROS_MASTER_URI"], "/s1u_power")
    vital(watch_driver, power, lambda: driver_process(ServerProxy(os.environ["ROS_MASTER_URI"])))
    print("power of this robot on %s" % path, flush=True)
    threading.Event().wait()


if __name__ == "__main__":
    main()
