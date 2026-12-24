"""The home pose of an S1U (the vendor control centre's 初始姿势 without its page), served by power_service.py: one
press (check, then start) sends the vendor's control process pose_running, and Pose watches the movement and stops it
at any refusal, a lost control source, unread joints or MOVE_SECONDS without arriving. Every time is this machine's
monotonic clock."""
import threading
import time

import host
import power
from monitor import reports
from vendor_control import Feed, tell_vendor

PERMIT_SECONDS, QUIET_SECONDS = 3.0, 5.0  # the permit of a check; after a stop nothing starts (longer than any permit)
MOVE_SECONDS = 10.0  # the vendor's movement takes at most 5 s, and its collision check
STOP_PERIOD = 0.25  # between the pose_stops repeated while the movement is being stopped
TAKEN_BACK_SECONDS = 0.6  # the vendor takes a pose_stop back 0.5 s after it; a movement started before that is lost
MOVED_RADIANS = 0.02
UNMOVED_SECONDS = 6.0  # a robot that has not moved by then was at home already
# The desired pose is looked at every POSE_CHECK_SECONDS, every POSE_AWAY_SECONDS while home is wanted and the robot is
# not there (so that it sets off within a second of its driver coming up), and at once at a new press.
POSE_CHECK_SECONDS, POSE_AWAY_SECONDS, POSE_RETRY_SECONDS = 5.0, 1.0, 30.0
# What takes a robot over while its home is wanted (external control, a Run, a batch test): the robot leaves its
# desired home (pose-state released) until a later press, rlark.io/robot-pose "home.<when>" set anew.
RELEASES = ("control_source", "teleoperation", "claimed", "in_use")
HOLD_SECONDS = 3.0  # an operator's hold-to-move lasts this long without a renewal


class Hold:
    """An operator's hold-to-move under way (``request``; "": none): the movement goes on until ``deadline``, which each
    newer ``revision`` of the request renews."""

    def __init__(self, request="", deadline=0.0, revision=0):
        self.request, self.deadline, self.revision = request, deadline, revision

    def lapsed(self):
        return bool(self.request) and time.monotonic() >= self.deadline

    def renew(self, request, revision, remaining, valid):
        """Renewed by a newer ``revision`` of its request (``remaining`` seconds left), or ended: its Node is no longer
        ``valid``, it lapsed or another request came. A cached observation or a reordered watch event never extends
        it, even if the wall clock moves backwards."""
        if not valid or self.lapsed():
            self.deadline = 0.0
        elif revision > self.revision:
            self.revision = revision
            renewed = request == self.request and 0 < remaining <= HOLD_SECONDS + 0.1
            self.deadline = time.monotonic() + min(HOLD_SECONDS, remaining) if renewed else 0.0


class Movement:
    """One home movement from its start to its end: for an operator's ``hold`` or none, for the ``press`` (the desired
    pose's value then), ``taking`` the robot from its Run for as long (Power.mirror), or started by the service itself for
    the desired pose (``auto``)."""

    def __init__(self, hold=None, press=None, taking=False, auto=False):
        self.hold, self.press, self.taking, self.auto = hold or Hold(), press, taking, auto
        self.commanded = False  # pose_running was sent


class Pose:
    """The home movement: one press starts it (check, start), ``serve`` watches it and stops it."""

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
        self.movement = Movement()  # the one under way, or none's
        self.hold_report = None  # what became of the last operator's hold
        self.desired, self.state_name = "", ""
        self.released, self.waiting = "", ""  # what took the desired home over, why the robot is not there
        self.label = None  # the desired pose's value; None until the Node was read
        self.retry_after = 0.0
        # The press that took the robot from its Run, once: after it a Run takes it over again (released).
        self.taken_for = None

    def refusal(self, take=False):
        """Why the robot may not be moved home now, or "". A Run's claim or use refuses it unless the movement takes
        the robot (``take``, a person's press)."""
        state, lease = self.power.monitor.state(), host.maintenance()
        take = take or self.movement.taking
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
        teleoperated = any(code.startswith("15") and code[3] == "1" for code in self.power.monitor.codes)  # the VR driver's
        if teleoperated:
            return "teleoperation"
        if self.power.restart.running():
            return "restarting"
        if self.power.repairing not in ("", "limit"):  # the limit step moves the robot home itself
            return "repairing"
        # The Node's claim too: the claim file is withheld while RLark takes the robot (a maintenance's lease), and
        # a movement started as that lease ends would run under the Run's robot before the file is written back.
        if not take and (host.CLAIM_FILE.exists() or self.power.claim()):
            return "claimed"
        if not take and host.marks():
            return "in_use"
        return "maintenance: %s" % lease["why"] if lease and lease["kind"] else ""

    def unwanted(self):
        """Why the movement under way must not go on, or ""."""
        if self.movement.hold.lapsed():
            return "operator_hold_expired"
        return self.why if time.monotonic() < self.quiet_until else self.refusal()

    def busy(self, roll_call=False, take=False):
        if not roll_call and self.roll_call and self.roll_call.active():
            return "roll_call_busy"
        if self.moving:
            return "moving"
        return "just_stopped" if time.monotonic() < self.quiet_until else self.refusal(take)

    def check(self, take=False):
        """(HTTP status, body): a permit to start, for PERMIT_SECONDS."""
        refused = self.busy(take=take)
        if not refused:
            feed = Feed(self.address)
            refused = feed.refusal()
            feed.closed = True
        if refused:
            return 409, dict(reason=refused, state=self.power.monitor.state())
        return 200, dict(before=time.monotonic() + PERMIT_SECONDS)

    def start(self, before, held=None, *, roll_call=False, take=False, auto=False):
        """(HTTP status, body) of a movement started under the permit ``before`` (check), for an operator's hold
        (``held``) only while that lasts."""
        with self.lock:
            refused = self.busy(roll_call, take) or ("" if time.monotonic() < before else "expired")
            if refused:
                return 409, dict(reason=refused, state=self.power.monitor.state())
            if held and held.lapsed():
                return 409, dict(reason="operator_hold_expired")
            self.movement = Movement(held, self.label, take, auto)
            self.moving, self.lowering, self.state_name = True, False, "moving"
            if take:
                self.taken_for = self.label
                self.power.mirror()
            self.decided.clear()
            self.rest.clear()
            self.tell("moving", "")
            self.wanted.set()
            self.look.set()
        return 202, dict(moving=True)

    def hold(self, request, revision, until):
        """An operator's hold-to-move ``request`` started, taking the robot, for as long as it is renewed (its wall
        clock ``until`` in ms, at most HOLD_SECONDS ahead); a refusal is reported as the hold's outcome."""
        status, permit = self.check(take=True)
        if status == 200:
            deadline = time.monotonic() + min(HOLD_SECONDS, until / 1000 - time.time())
            status, permit = self.start(permit["before"], Hold(request, deadline, revision), take=True)
        if status != 202:
            self.hold_report = dict(request_id=request, phase="refused", reason=permit["reason"], at=time.time())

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
        if self.movement.hold.request:
            self.hold_report = dict(self.report, request_id=self.movement.hold.request)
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
        movement = self.movement
        movement.auto = False
        if phase == "arrived":
            self.state_name, self.waiting = "home", ""
        elif self.desired == "home":
            # A movement that did not get there, or a live SDK program that keeps the control, waits
            # POSE_RETRY_SECONDS; one stopped before it set off POSE_CHECK_SECONDS. A press made meanwhile does not.
            self.state_name, self.waiting = "away" if movement.commanded else "waiting", reason or phase
            pause = POSE_RETRY_SECONDS if movement.commanded or reason == "control_not_taken" else POSE_CHECK_SECONDS
            self.retry_after = 0.0 if self.label != movement.press else time.monotonic() + pause
        self.decided.set()
        self.rest.set()
        self.movement = Movement()
        if movement.taking:  # the Run gets its robot back
            self.power.mirror()
        self.moving = False  # last: from here on another start may begin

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
        if not self.desired and self.moving and self.movement.auto:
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
        frames = []
        if not refused:
            feed = Feed(self.address)
            refused, frames = feed.refusal(), feed.frames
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
            status, answer = self.start(time.monotonic() + PERMIT_SECONDS, take=take, auto=True)
            if status != 202:  # nothing was sent: looked at again next time
                self.state_name, self.waiting = "waiting", answer["reason"]

    def prepare(self, feed):
        """The vendor's page holds the control of the robot, taken from a finished SDK program if need be (a movement
        that takes the robot first waits for the device layer to release the Run's session); why not, or ""."""
        until = time.monotonic() + power.RELEASE_SECONDS
        while self.movement.taking and host.DEVICE_MARK in host.marks() and time.monotonic() < until:  # then on all the same
            refused = self.unwanted()
            if refused:
                return refused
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
        self.movement.commanded = True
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
        while not self.sinking():
            now = time.monotonic()
            if now < self.quiet_until or not taken:
                if self.vendor("pose_stop") and not taken:
                    taken, self.quiet_until = True, max(self.quiet_until, time.monotonic() + QUIET_SECONDS)
            if now >= self.quiet_until + TAKEN_BACK_SECONDS:
                if self.over(feed, taken):
                    break
                if self.report["phase"] != "failed":
                    self.tell("failed", "not_stopped")
            if feed.still(0.3):
                self.rest.set()
            else:
                self.rest.clear()
            time.sleep(STOP_PERIOD)
        self.end(feed, phase, reason)

    def sinking(self):
        """Whether the robot was lowered and its driver or power is gone."""
        state = self.power.monitor.state()
        return self.lowering and state["monitor"] and not (state["powered"] and state["driver"])

    def over(self, feed, taken):
        """Whether the movement being stopped has ended: the robot lies still by the stop the vendor took (``taken``)
        or without a driver, or something else steers it."""
        still = feed.still(1.0)
        if feed.source not in (None, "WEB") or (taken and still):
            return True
        return not reports(self.power.monitor.codes, "13") and still is not False  # its driver's codes as last heard
