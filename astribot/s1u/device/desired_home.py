"""The home pose as the Node's desired state, and what became of it: pose.py looks at the robot, moves it and says what
it found; this decides whether the robot is to set off. Every time is this machine's monotonic clock."""
import time

import kube
from vendor_control import STEERED

# The desired pose is looked at every POSE_CHECK_SECONDS, every POSE_AWAY_SECONDS while home is wanted and the robot is
# not there (so that it sets off within a second of its driver coming up), and at once at a new press.
POSE_CHECK_SECONDS, POSE_AWAY_SECONDS, POSE_RETRY_SECONDS = 5.0, 1.0, 30.0
# What takes a robot over while its home is wanted (external control, a Run, a batch test): the robot leaves its
# desired home (pose-state released) until a later press, rlark.io/robot-pose "home.<when>" set anew. Each is the code
# of a refusal, "<code>" or "<code>: <detail>".
RELEASES = (STEERED, "teleoperation", "claimed", "in_use")


class DesiredHome:
    """``state``: the Node's pose-state ("": not wanted), where the robot is: home, moving, waiting (it may not be moved
    now), away (a movement did not get it there; tried again after POSE_RETRY_SECONDS or at a new press) or released
    (taken over: RELEASES); ``waiting``: why it is not home."""

    def __init__(self):
        self.label = None  # the desired pose's value; None until the Node was read
        self.desired = False
        self.state, self.waiting = "", ""
        self.released = ""  # what took the robot over since the last press
        self.retry_after = 0.0
        # The press that took the robot from its Run, once: after it a Run takes it over again (released).
        self.taken_for = None

    def want(self, label):
        """The desired pose as the Node says: "home.<when>" (each press a new value), or any; a new value takes a
        released robot up again. Whether it is a new press for home."""
        self.desired = label.split(".")[0] == "home"
        if label == self.label:
            return False
        if self.label is None:
            # A press this service finds at its start was pressed before it, not now: it takes no Run's robot, or every
            # restart of the Addon would move each robot a Run holds home.
            self.taken_for = label
        self.label, self.released = label, ""
        if self.desired:  # not held behind an earlier failure's retry
            self.retry_after = 0.0
        return self.desired

    def look_seconds(self):
        """How long until the next look, unless a press or a start comes first."""
        return POSE_AWAY_SECONDS if self.desired and self.state != "home" else POSE_CHECK_SECONDS

    def sought(self):
        """Whether the robot is to be home and nothing took it over since the press."""
        if not self.desired:
            self.state = self.waiting = ""
        return self.desired and not self.released

    def found(self, refused, at_home):
        """The robot sought was looked at: why it may not be moved home (``refused``, "" if it may) and whether it is
        there. Whether it is to set off."""
        if refused.split(":")[0] in RELEASES:
            self.released, self.state, self.waiting = refused, "released", refused
            kube.say("home: released, %s" % refused)
        elif refused:
            self.wait(refused)
        elif at_home:
            self.state, self.waiting, self.taken_for = "home", "", self.label
        return not refused and not at_home

    def wait(self, reason):
        """The robot sought may not be moved home now, for ``reason``: looked at again."""
        self.state, self.waiting = "waiting", reason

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
