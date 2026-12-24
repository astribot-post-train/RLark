"""The vendor's camera driver restarted, by the video container's ladder (DriverRestarts) and revival and by the power
service's repair."""
import time

from camera_switch import camera_switching

SERVICE = "/astribot_system_monitor/camera_control_command"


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


class DriverRestarts:
    """The ladder's restarts of the driver (camera_recovery.py): ``restart`` makes one, and raises when the vendor's
    service is away; ``event(reason, message, kind)`` tells the Node."""

    def __init__(self, restart, event, clock):
        self.restart, self.event, self.clock = restart, event, clock
        self.last_at = -float("inf")  # its blank is not revive's
        self.unanswered = False  # the vendor's service failed the last one
        self.vain_since = None  # since when none could be made, or brought frames back

    def make(self, views, why):
        """(restarted, what came of it); an Event either way."""
        self.last_at = self.clock()
        try:
            self.restart()
        except Exception as error:  # the vendor's monitor is away or refused: said, and tried again
            self.unanswered = True
            self.event("CameraDriverRestart", "the camera driver was not restarted for %s (%s): %s" % (
                ", ".join(views), why, error), "Warning")
            return False, "vendor service failed: %s" % error
        self.unanswered = False
        self.event("CameraDriverRestart", "the camera driver restarted for %s (%s)" % (", ".join(views), why), "Normal")
        return True, "restarted"

    def not_in_vain(self):
        """One was made for cameras of their own, or a camera sends."""
        self.vain_since = None

    def vain_seconds(self, now):
        """How long the restarts have been in vain, the one just made among them."""
        if self.vain_since is None:
            self.vain_since = now
        return now - self.vain_since
