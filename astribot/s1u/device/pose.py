"""The home pose of an S1U (the vendor control centre's 初始姿势 without its page), served by power_service.py: one
press (check, then start) sends the vendor's control process pose_running, and Pose watches the movement and stops it
at any refusal, a lost control source, unread joints or MOVE_SECONDS without arriving. Every time is this machine's
monotonic clock."""
import json
import socket
import threading
import time
from urllib.request import Request, urlopen

import power

PERMIT_SECONDS, QUIET_SECONDS = 3.0, 5.0  # the permit of a check; after a stop nothing starts (longer than any permit)
MOVE_SECONDS = 10.0  # the vendor's movement takes at most 5 s, and its collision check
STOP_PERIOD = 0.25  # between the pose_stops repeated while the movement is being stopped
TAKEN_BACK_SECONDS = 0.6  # the vendor takes a pose_stop back 0.5 s after it; a movement started before that is lost
# The home pose (the vendor's move_to_home): the arms and the head; the torso's differs with the motors' version, and it
# is only looked at for being at rest.
HOME = [0.159, -0.022, -1.42, 1.66, -0.345, 0.115, 0.125, -0.159, -0.022, 1.42, 1.66, 0.345, 0.115, -0.125, 0.0, 0.0]
HOME_RADIANS, MOVED_RADIANS, STILL_RADIANS = 0.05, 0.02, 0.01
HEAD_RADIANS = 0.15  # the head comes to rest further from HOME than the arms
TOLERANCE = [HOME_RADIANS] * 14 + [HEAD_RADIANS] * 2
UNMOVED_SECONDS = 6.0  # a robot that has not moved by then was at home already
# The desired pose is looked at every POSE_CHECK_SECONDS, every POSE_AWAY_SECONDS while home is wanted and the robot is
# not there (so that it sets off within a second of its driver coming up), and at once at a new press.
POSE_CHECK_SECONDS, POSE_AWAY_SECONDS, POSE_RETRY_SECONDS = 5.0, 1.0, 30.0
# What takes a robot over while its home is wanted (external control, a Run, a batch test): the robot leaves its
# desired home (pose-state released) until a later press, rlark.io/robot-pose "home.<when>" set anew.
RELEASES = ("control_source", "teleoperation", "claimed", "in_use")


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
        self.released, self.waiting = "", ""  # what took the desired home over, why the robot is not there
        self.label = None  # the desired pose's value; None until the Node was read
        self.retry_after = 0.0
        self.commanded = False  # pose_running was sent for the movement under way
        self.started_for = None  # the press the movement under way was started for
        # A person's press takes the robot from its Run for the movement (Power.mirror); the desired pose's value it
        # did so for, once: after it a Run takes the robot over again (released).
        self.taking, self.taken_for = False, None

    def refusal(self, take=False):
        """Why the robot may not be moved home now, or "". A Run's claim or use refuses it unless the movement takes
        the robot (``take``, a person's press)."""
        state, lease = self.power.state(), power.maintenance()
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
        # The Node's claim too: the claim file is withheld while RLark takes the robot (a maintenance's lease), and
        # a movement started as that lease ends would run under the Run's robot before the file is written back.
        if not take and (power.CLAIM_FILE.exists() or self.power.node.get("labels", {}).get(power.CLAIM)):
            return "claimed"
        if not take and power.marks():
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

    def hold(self, request, revision, until):
        """An operator's hold-to-move ``request`` started, taking the robot, for as long as it is renewed (its wall
        clock ``until`` in ms, at most 3 s ahead); a refusal is reported as the hold's outcome."""
        status, permit = self.check(take=True)
        if status == 200:
            deadline = time.monotonic() + min(3.0, until / 1000 - time.time())
            status, permit = self.start(permit["before"], request, deadline, revision, take=True)
        if status != 202:
            self.operator_hold_report = dict(request_id=request, phase="refused", reason=permit.get("reason", "unknown"),
                                             at=time.time())

    def renew_hold(self, request, revision, remaining, valid):
        """The hold under way renewed by a newer ``revision`` of its request (``remaining`` seconds left), or ended:
        its Node is no longer ``valid``, it lapsed or another request came. A cached observation or a reordered watch
        event never extends it, even if the wall clock moves backwards."""
        now = time.monotonic()
        if not valid or now >= self.operator_hold_deadline:
            self.operator_hold_deadline = 0
        elif revision > self.operator_hold_revision:
            self.operator_hold_revision = revision
            renewed = request == self.operator_hold_id and 0 < remaining <= 3.1
            self.operator_hold_deadline = now + min(3.0, remaining) if renewed else 0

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
            if self.label is None:
                # A press this service finds at its start was pressed before it, not now: it takes no Run's robot,
                # or every restart of the Addon would move each robot a Run holds home.
                self.taken_for = label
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
        until = time.monotonic() + power.RELEASE_SECONDS
        while self.taking and power.DEVICE_MARK in power.marks() and time.monotonic() < until:  # then on all the same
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
