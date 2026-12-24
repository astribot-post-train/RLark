"""The home pose of an S1U (the vendor control centre's 初始姿势 without its page), served by power_service.py: one
press (check, then start) sends the vendor's control process pose_running, and Pose watches the movement and stops it
at any refusal, a lost control source, unread joints or MOVE_SECONDS without arriving; it starts one by itself while the
Node wants the robot home (desired_home.py). Every time is this machine's monotonic clock."""
import threading
import time

import host
import kube
from desired_home import DesiredHome
from monitor import reports
from robot import HOME
from vendor_control import Feed, tell_vendor

PERMIT_SECONDS, QUIET_SECONDS = 3.0, 5.0  # the permit of a check; after a stop nothing starts (longer than any permit)
MOVE_SECONDS = 10.0  # the vendor's movement takes at most 5 s, and its collision check
STOP_PERIOD = 0.25  # between the pose_stops repeated while the movement is being stopped
TAKEN_BACK_SECONDS = 0.6  # the vendor takes a pose_stop back 0.5 s after it; a movement started before that is lost
MOVED_RADIANS = 0.02
UNMOVED_SECONDS = 6.0  # a robot that has not moved by then was at home already
HOLD_SECONDS = 3.0  # an operator's hold-to-move lasts this long without a renewal


class Hold:
    """An operator's hold-to-move ``request`` under way ("": none), until ``deadline``."""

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
    """One home movement: for an operator's ``hold`` or none, at the ``press`` that was the desired pose's value then,
    or started by the service itself for the desired pose (``auto``)."""

    def __init__(self, hold=None, press=None, auto=False):
        self.hold, self.press, self.auto = hold or Hold(), press, auto
        self.commanded = False  # pose_running was sent


class Pose:
    """The home movement: one press starts it (check, start), ``serve`` watches it and stops it. ``roll_call``: the one
    under way (roll_call_record.UnderWay), which every stop interrupts. ``restarting()``: whether a restart a Run asked
    for is under way. A movement that takes the ``robot`` (robot.Robot) from its Run does for as long as it lasts."""

    def __init__(self, robot, restarting, address, roll_call):
        self.robot, self.restarting, self.address, self.roll_call = robot, restarting, address, roll_call
        self.home = DesiredHome()
        self.lock = threading.Lock()  # one start at a time
        # A movement a process before this one started may still run: quiet and being stopped until serve says
        # otherwise.
        self.moving, self.why, self.quiet_until = True, "service_restarted", time.monotonic() + QUIET_SECONDS
        self.lowering = False  # somebody lowered the robot: once its driver is gone its arms sink, left in peace
        self.wanted = threading.Event()  # a start for serve
        self.look = threading.Event()  # serve looks now: a start or a new press
        self.decided, self.rest = threading.Event(), threading.Event()  # pose_running is behind it; it lies still
        self.decided.set()
        self.report = dict(phase="stopping", reason="service_restarted", at=time.time())
        self.movement = Movement()  # the one under way, or none's
        self.hold_report = None  # what became of the last operator's hold

    def refusal(self, take=False):
        """Why the robot may not be moved home now, or "". A Run's claim or use refuses it unless the movement takes
        the robot (``take``, a person's press)."""
        state = self.robot.monitor.state()
        take = take or HOME in self.robot.takers
        if not state["monitor"]:
            return "vendor_monitor_down"
        if self.robot.desired.state != "ready":
            return "desired"
        if state["emergency_stop"]:
            return "estop"
        if state["errors"]:
            return "fault: %s" % ",".join(state["errors"])
        if not state["powered"]:
            return "not_powered"
        if not state["driver"]:
            return "driver_not_running"
        if any(code.startswith("15") and code[3] == "1" for code in self.robot.monitor.codes):  # the VR driver's
            return "teleoperation"
        if self.restarting():
            return "restarting"
        if self.robot.repairing not in ("", "limit"):  # the limit step moves the robot home itself
            return "repairing"
        # The Node's claim too: the claim file is withheld while RLark takes the robot (a maintenance's lease), and
        # a movement started as that lease ends would run under the Run's robot before the file is written back.
        if not take and (host.CLAIM_FILE.exists() or self.robot.claim()):
            return "claimed"
        if not take and host.marks():
            return "in_use"
        return host.maintenance_refusal(host.maintenance())

    def unwanted(self):
        """Why the movement under way must not go on, or ""."""
        if self.movement.hold.lapsed():
            return "operator_hold_expired"
        return self.why if time.monotonic() < self.quiet_until else self.refusal()

    def busy(self, take):
        """Why no movement but a roll call's own may start now, or ""."""
        return "roll_call_busy" if self.roll_call.active() else self.unready(take)

    def unready(self, take):
        if self.moving:
            return "moving"
        return "just_stopped" if time.monotonic() < self.quiet_until else self.refusal(take)

    def check(self, take=False):
        """(HTTP status, body): a permit to start, for PERMIT_SECONDS."""
        refused = self.busy(take) or self.hear()[0]
        if refused:
            return 409, dict(reason=refused, state=self.robot.monitor.state())
        return 200, dict(before=time.monotonic() + PERMIT_SECONDS)

    def start(self, before, held=None, *, take=False, auto=False):
        """begin, unless a roll call has the robot."""
        if self.roll_call.active():
            return 409, dict(reason="roll_call_busy", state=self.robot.monitor.state())
        return self.begin(before, held, take=take, auto=auto)

    def begin(self, before, held=None, *, take=False, auto=False):
        """(HTTP status, body) of a movement started under the permit ``before`` (check), for an operator's hold
        (``held``) only while that lasts."""
        with self.lock:
            refused = self.unready(take) or ("" if time.monotonic() < before else "expired")
            if refused:
                return 409, dict(reason=refused, state=self.robot.monitor.state())
            if held and held.lapsed():
                return 409, dict(reason="operator_hold_expired")
            self.movement = Movement(held, self.home.label, auto)
            self.moving, self.lowering = True, False
            self.home.set_off(take)
            if take:
                self.robot.take(HOME)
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

    def stop(self, why="stop"):
        self.roll_call.interrupt(why)
        return self.stop_moving(why)

    def stop_moving(self, why):
        """Takes no lock, so that nothing holds it up: whether the vendor took the pose_stop, or none was needed."""
        self.why, self.quiet_until = why, time.monotonic() + QUIET_SECONDS
        return not self.moving or self.vendor("pose_stop")

    def halt(self, why):
        """Stops before something else does with the robot what it does, whatever became of the stop."""
        self.roll_call.interrupt(why)
        with self.lock:  # a start that was accepted is seen here
            moving = self.moving
        if moving:
            self.stop(why)  # a roll call may have become active since
            if not (self.decided.wait(2.5) and self.rest.wait(1.0)):
                kube.say("the home movement is not known to have stopped before %s" % why)

    def give_way(self, action):
        """The robot is lowered by ``action``."""
        self.halt(action)
        self.lowering = True

    def terminate(self):
        """The process ends: a movement is stopped as by the button, which is waited for."""
        self.stop("service_restarted")
        until = time.monotonic() + QUIET_SECONDS + 2.0
        while (self.moving or self.roll_call.active()) and time.monotonic() < until:
            time.sleep(0.05)

    def vendor(self, message, **data):
        try:
            tell_vendor(self.address, dict(msg_id=message, data=data), 1.0)
            return True
        except Exception as error:
            kube.say("%s failed: %s" % (message, error))
            return False

    def tell(self, phase, reason):
        self.report = dict(phase=phase, reason=reason, at=time.time())
        if self.movement.hold.request:
            self.hold_report = dict(self.report, request_id=self.movement.hold.request)
        self.robot.changed.set()
        kube.say("home: %s %s" % (phase, reason))

    def serve(self):
        """Whatever moved when this process started is stopped, then one movement after another, the pose looked at
        between them (here, not on the convergence's thread: a look waits up to a second for the vendor)."""
        feed = Feed(self.address)
        self.settle(feed, "stopped", "service_restarted")
        while True:
            self.look.wait(self.home.look_seconds())
            self.look.clear()
            if self.wanted.is_set():
                self.wanted.clear()
                self.run()
            else:
                published = self.home.state, self.home.waiting
                self.seek_home()
                if (self.home.state, self.home.waiting) != published:  # on the Node at once, as tell() does
                    self.robot.changed.set()

    def want(self, label):
        """The desired pose as the Node says (DesiredHome.want): a new press is looked at now, and a movement this
        service started for it stops once it is no longer wanted."""
        if self.home.want(label):
            self.look.set()
        if not self.home.desired and self.moving and self.movement.auto:
            self.stop("desired_pose_cleared")

    def seek_home(self):
        """The robot moved home when it is wanted there, idle and ready; otherwise ``home`` says why not."""
        if not self.home.sought():
            return
        take = self.home.taken_for != self.home.label  # a new press takes the robot from its Run, once
        refused, at_home = self.busy(take), False
        if refused in ("moving", "just_stopped") or (not refused and time.monotonic() < self.home.retry_after):
            return
        if not refused:
            refused, at_home = self.hear()
        if self.home.found(refused, at_home):
            status, answer = self.start(time.monotonic() + PERMIT_SECONDS, take=take, auto=True)
            if status != 202:  # nothing was sent: looked at again next time
                self.home.state, self.home.waiting = "waiting", answer["reason"]

    def hear(self):
        """(why the vendor's control process would not move the robot now or "", whether the robot is at home)."""
        feed = Feed(self.address)
        refused, frames = feed.refusal(), feed.frames
        feed.closed = True
        if refused or not frames:
            return refused or "joints_not_read", False
        return "", frames[-1][2] < 1.0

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
        self.home.ended(movement, phase, reason)
        self.decided.set()
        self.rest.set()
        self.movement = Movement()
        if HOME in self.robot.takers:
            self.robot.give_back(HOME)
        self.moving = False  # last: from here on another start may begin

    def prepare(self, feed):
        """The vendor's page holds the control of the robot, taken from a finished SDK program if need be (a movement
        that takes the robot first waits for the device layer to release the Run's session); why not, or ""."""
        until = time.monotonic() + host.RELEASE_SECONDS  # then on all the same
        while HOME in self.robot.takers and host.DEVICE_MARK in host.marks() and time.monotonic() < until:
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
        """The movement being stopped (repeat_stop) until it has ended (over); while it is not known to have, it is
        not_stopped, a further stop does the same again and nothing starts. One that is lowered moves no more once its
        driver or power is gone: its arms only sink."""
        self.tell("stopping", reason)
        self.quiet_until, taken = max(self.quiet_until, time.monotonic() + QUIET_SECONDS), False
        while not self.sinking():
            now = time.monotonic()
            taken = self.repeat_stop(now, taken)
            if now >= self.quiet_until + TAKEN_BACK_SECONDS:
                if self.over(feed, taken):
                    break
                if self.report["phase"] != "failed":
                    self.tell("failed", "not_stopped")
            (self.rest.set if feed.still(0.3) else self.rest.clear)()
            time.sleep(STOP_PERIOD)
        self.end(feed, phase, reason)

    def repeat_stop(self, now, taken):
        """pose_stop until QUIET_SECONDS after the last stop and after the first one the vendor took (a blocked vendor
        runs pose_running late, and its check begins then): whether it has ``taken`` one."""
        if taken and now >= self.quiet_until:
            return True
        took = self.vendor("pose_stop")
        if took and not taken:
            self.quiet_until = max(self.quiet_until, time.monotonic() + QUIET_SECONDS)
        return taken or took

    def sinking(self):
        """Whether the robot was lowered and its driver or power is gone."""
        state = self.robot.monitor.state()
        return self.lowering and state["monitor"] and not (state["powered"] and state["driver"])

    def over(self, feed, taken):
        """Whether the movement being stopped has ended: the robot lies still by the stop the vendor took (``taken``)
        or without a driver, or it is under another control source than the page's, its Run's or a person's."""
        still = feed.still(1.0)
        if feed.source not in (None, "WEB") or (taken and still):
            return True
        return not reports(self.robot.monitor.codes, "13") and still is not False  # its driver's codes as last heard
