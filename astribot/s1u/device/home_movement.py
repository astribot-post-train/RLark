"""One home movement of an S1U by its vendor's control process (pose.py says when one may start): pose_running sent and
watched, and stopped at any refusal, a lost control source, unread joints or MOVE_SECONDS without arriving. Every time
is this machine's monotonic clock."""
import threading
import time
from dataclasses import dataclass, field
from typing import Optional

import host
import kube
from monitor import reports
from robot import HOME
from vendor_control import Feed, tell_vendor

QUIET_SECONDS = 5.0  # after a stop nothing starts for this long, longer than any permit (pose.PERMIT_SECONDS)
MOVE_SECONDS = 10.0  # the vendor's movement takes at most 5 s, and its collision check
STOP_PERIOD = 0.25  # between the pose_stops repeated while the movement is being stopped
TAKEN_BACK_SECONDS = 0.6  # the vendor takes a pose_stop back 0.5 s after it; a movement started before that is lost
MOVED_RADIANS = 0.02
UNMOVED_SECONDS = 6.0  # a robot that has not moved by then was at home already
HOLD_SECONDS = 3.0  # an operator's hold-to-move lasts this long without a renewal


@dataclass
class Hold:
    """An operator's hold-to-move ``request`` under way ("": none), until ``deadline``."""
    request: str = ""
    deadline: float = 0.0
    revision: int = 0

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


@dataclass
class Movement:
    """One home movement: for an operator's ``hold`` or none, at the ``press`` that was the desired pose's value then,
    or started by the service itself for the desired pose (``auto``)."""
    hold: Hold = field(default_factory=Hold)
    press: Optional[str] = None
    auto: bool = False
    commanded: bool = False  # pose_running was sent


class Mover:
    """The home movement of ``robot`` (robot.Robot), one at a time: set off, then run on the thread that calls ``run``,
    stopped from any. ``home`` (desired_home.DesiredHome) is told how each ended; ``refusal()``: why the robot may not
    be moved now, or ""."""

    def __init__(self, robot, home, address, refusal):
        self.robot, self.home, self.address, self.refusal = robot, home, address, refusal
        # A movement a process before this one started may still run: quiet and being stopped until stop_earlier has.
        self.moving, self.why, self.quiet_until = True, "service_restarted", time.monotonic() + QUIET_SECONDS
        self.lowering = False  # somebody lowered the robot: once its driver is gone its arms sink, left in peace
        self.decided, self.rest = threading.Event(), threading.Event()  # pose_running is behind it; it lies still
        self.decided.set()
        self.report = dict(phase="stopping", reason="service_restarted", at=time.time())
        self.movement = Movement()  # the one under way, or none's
        self.hold_report = None  # what became of the last operator's hold

    def quiet(self):
        return time.monotonic() < self.quiet_until

    def set_off(self, movement):
        """``movement`` accepted: it moves from here on, for whoever asks, until end."""
        self.movement, self.moving, self.lowering = movement, True, False
        self.decided.clear()
        self.rest.clear()

    def unwanted(self):
        """Why the movement under way must not go on, or ""."""
        if self.movement.hold.lapsed():
            return "operator_hold_expired"
        return self.why if self.quiet() else self.refusal()

    def stop(self, why):
        """Takes no lock, so that nothing holds it up: whether the vendor took the pose_stop, or none was needed."""
        self.why, self.quiet_until = why, time.monotonic() + QUIET_SECONDS
        return not self.moving or self.vendor("pose_stop")

    def wait_stopped(self):
        """Whether the movement being stopped is known to lie still, waited for as long as a stop takes."""
        return self.decided.wait(2.5) and self.rest.wait(1.0)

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

    def hear(self):
        """(why the vendor's control process would not move the robot now or "", whether the robot is at home)."""
        feed = Feed(self.address)
        refused, frames = feed.refusal(), feed.frames
        feed.closed = True
        if refused or not frames:
            return refused or "joints_not_read", False
        return "", frames[-1][2] < 1.0

    def refuse_hold(self, request, reason):
        self.hold_report = dict(request_id=request, phase="refused", reason=reason, at=time.time())

    def stop_earlier(self):
        """Whatever moved when this process started is stopped."""
        self.settle(Feed(self.address), "stopped", "service_restarted")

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
