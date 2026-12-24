"""The home pose as the Node's desired state (pose.py moves the robot): the robot goes home by itself while it is wanted
there, idle and ready, and otherwise says where it is and why. Every time is this machine's monotonic clock."""
import time

from vendor_control import Feed

# The desired pose is looked at every POSE_CHECK_SECONDS, every POSE_AWAY_SECONDS while home is wanted and the robot is
# not there (so that it sets off within a second of its driver coming up), and at once at a new press.
POSE_CHECK_SECONDS, POSE_AWAY_SECONDS, POSE_RETRY_SECONDS = 5.0, 1.0, 30.0
# What takes a robot over while its home is wanted (external control, a Run, a batch test): the robot leaves its
# desired home (pose-state released) until a later press, rlark.io/robot-pose "home.<when>" set anew.
RELEASES = ("control_source", "teleoperation", "claimed", "in_use")


class DesiredHome:
    """Whether home is wanted of ``pose`` (pose.Pose), and what became of it: ``state`` (the Node's pose-state; "": not
    wanted) and ``waiting``, why the robot is not there."""

    def __init__(self, pose):
        self.pose = pose
        self.label = None  # the desired pose's value; None until the Node was read
        self.desired = False
        self.state, self.waiting = "", ""
        self.released = ""  # what took the robot over since the last press
        self.retry_after = 0.0
        # The press that took the robot from its Run, once: after it a Run takes it over again (released).
        self.taken_for = None

    def want(self, label):
        """The desired pose as the Node says: "home.<when>" (each press a new value), or any. A movement this service
        started for it stops once it is no longer wanted; a new value takes a released robot up again."""
        self.desired = label.split(".")[0] == "home"
        if label != self.label:
            if self.label is None:
                # A press this service finds at its start was pressed before it, not now: it takes no Run's robot,
                # or every restart of the Addon would move each robot a Run holds home.
                self.taken_for = label
            self.label, self.released = label, ""
            if self.desired:  # a new press: looked at now, not held behind an earlier failure's retry
                self.retry_after = 0.0
                self.pose.look.set()
        if not self.desired and self.pose.moving and self.pose.movement.auto:
            self.pose.stop("desired_pose_cleared")

    def look_seconds(self):
        """How long until the next look, unless a press or a start comes first."""
        return POSE_AWAY_SECONDS if self.desired and self.state != "home" else POSE_CHECK_SECONDS

    def reconcile(self):
        """The robot moved home when it is wanted there, idle and ready; otherwise ``state`` says where it is and
        ``waiting`` why: waiting (it may not be moved now), away (a movement did not get it there; tried again after
        POSE_RETRY_SECONDS or at a new press) or released (taken over: RELEASES)."""
        if not self.desired:
            self.state = self.waiting = ""
            return
        if self.released:
            return
        take = self.taken_for != self.label  # a new press takes the robot from its Run, once
        refused, at_home = self.pose.busy(take=take), False
        if refused in ("moving", "just_stopped") or (not refused and time.monotonic() < self.retry_after):
            return
        if not refused:
            refused, at_home = self.hear()
        if refused.split(":")[0] in RELEASES:
            self.released, self.state, self.waiting = refused, "released", refused
            print("%s home: released, %s" % (time.strftime("%F %T"), refused), flush=True)
        elif refused:
            self.state, self.waiting = "waiting", refused
        elif at_home:
            self.state, self.waiting, self.taken_for = "home", "", self.label
        else:
            status, answer = self.pose.start(self.pose.permit(), take=take, auto=True)
            if status != 202:  # nothing was sent: looked at again next time
                self.state, self.waiting = "waiting", answer["reason"]

    def hear(self):
        """(why the vendor's control process would not move the robot now or "", whether the robot is at home)."""
        feed = Feed(self.pose.address)
        refused, frames = feed.refusal(), feed.frames
        feed.closed = True
        if refused or not frames:
            return refused or "joints_not_read", False
        return "", frames[-1][2] < 1.0

    def set_off(self, take):
        """A home movement starts, for whomever, ``take``: taking the robot from its Run."""
        self.state = "moving"
        if take:
            self.taken_for = self.label

    def ended(self, movement, phase, reason):
        """What a ``movement`` that ended means for the desired home."""
        if phase == "arrived":
            self.state, self.waiting = "home", ""
        elif self.desired:
            # A movement that did not get there, or a live SDK program that keeps the control, waits
            # POSE_RETRY_SECONDS; one stopped before it set off POSE_CHECK_SECONDS. A press made meanwhile does not.
            self.state, self.waiting = "away" if movement.commanded else "waiting", reason or phase
            pause = POSE_RETRY_SECONDS if movement.commanded or reason == "control_not_taken" else POSE_CHECK_SECONDS
            self.retry_after = 0.0 if self.label != movement.press else time.monotonic() + pause
