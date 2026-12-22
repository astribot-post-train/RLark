"""The vendor's camera driver restarted, by the video container's ladder and revival and by the power service's
repair."""
import contextlib
import fcntl
import time
from pathlib import Path

SERVICE = "/astribot_system_monitor/camera_control_command"
CAMERA_SWITCH = Path("/camera/driver-switch.lock")  # in the Pod's camera directory, which the video container shares


@contextlib.contextmanager
def camera_switching():
    """The camera driver's stop and start one at a time across the Pod's containers: a restart's stop is not answered
    with a start before its own."""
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
