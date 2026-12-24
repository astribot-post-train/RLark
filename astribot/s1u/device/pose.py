"""The home pose of an S1U (the vendor control centre's 初始姿势 without its page), served by power_service.py: whether the
robot may be moved home now, the press that moves it (check, then start) and the home it is kept at while its Node wants
it there (desired_home.py). home_movement.py moves it and stops it. Every time is this machine's monotonic clock."""
import threading
import time

import home_movement
import host
import kube
from desired_home import DesiredHome
from home_movement import HOLD_SECONDS, Hold, Movement, Mover
from robot import HOME

PERMIT_SECONDS = 3.0  # the permit of a check


class Pose:
    """``mover``: the home movement of the ``robot`` (robot.Robot), by the vendor's control process at ``address``: one
    press starts it (check, start), ``serve`` runs it. ``roll_call``: the one under way (roll_call_record.UnderWay),
    which every stop interrupts. ``restarting()``: whether a restart a Run asked for is under way."""

    def __init__(self, robot, restarting, address, roll_call):
        self.robot, self.restarting, self.roll_call = robot, restarting, roll_call
        self.home = DesiredHome()
        self.mover = Mover(robot, self.home, address, self.refusal)
        self.lock = threading.Lock()  # one start at a time
        self.wanted = threading.Event()  # a start for serve
        self.look = threading.Event()  # serve looks now: a start or a new press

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

    def busy(self, take):
        """Why no movement but a roll call's own may start now, or ""."""
        return "roll_call_busy" if self.roll_call.active() else self.unready(take)

    def unready(self, take):
        if self.mover.moving:
            return "moving"
        return "just_stopped" if self.mover.quiet() else self.refusal(take)

    def check(self, take=False):
        """(HTTP status, body): a permit to start, for PERMIT_SECONDS."""
        refused = self.busy(take) or self.mover.hear()[0]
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
            self.mover.set_off(Movement(held or Hold(), self.home.label, auto))
            self.home.set_off(take)
            if take:
                self.robot.take(HOME)
            self.mover.tell("moving", "")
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
            self.mover.refuse_hold(request, permit["reason"])

    def stop(self, why="stop"):
        self.roll_call.interrupt(why)
        return self.mover.stop(why)

    def halt(self, why):
        """Stopped before something else acts on the robot, whatever became of the stop."""
        self.roll_call.interrupt(why)
        with self.lock:  # a start that was accepted is seen here
            moving = self.mover.moving
        if moving:
            self.stop(why)  # a roll call may have become active since
            if not self.mover.wait_stopped():
                kube.say("the home movement is not known to have stopped before %s" % why)

    def give_way(self, action):
        """The robot is lowered by ``action``."""
        self.halt(action)
        self.mover.lowering = True

    def terminate(self):
        """The process ends: a movement is stopped as by the button, which is waited for."""
        self.stop("service_restarted")
        until = time.monotonic() + home_movement.QUIET_SECONDS + 2.0
        while (self.mover.moving or self.roll_call.active()) and time.monotonic() < until:
            time.sleep(0.05)

    def serve(self):
        """Whatever moved when this process started is stopped, then one movement after another, the pose looked at
        between them (here, not on the convergence's thread: a look waits up to a second for the vendor)."""
        self.mover.stop_earlier()
        while True:
            self.look.wait(self.home.look_seconds())
            self.look.clear()
            if self.wanted.is_set():
                self.wanted.clear()
                self.mover.run()
            else:
                published = self.home.state, self.home.waiting
                self.seek_home()
                if (self.home.state, self.home.waiting) != published:  # on the Node at once, as Mover.tell does
                    self.robot.changed.set()

    def want(self, label):
        """The desired pose as the Node says: a movement this service started for it stops once it is not wanted."""
        if self.home.want(label):
            self.look.set()
        if not self.home.desired and self.mover.moving and self.mover.movement.auto:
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
            refused, at_home = self.mover.hear()
        if self.home.found(refused, at_home):
            status, answer = self.start(time.monotonic() + PERMIT_SECONDS, take=take, auto=True)
            if status != 202:  # nothing was sent: looked at again next time
                self.home.wait(answer["reason"])
