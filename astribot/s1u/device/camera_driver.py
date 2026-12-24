"""The vendor's camera driver restarted, by the video container's ladder and revival and by the power service's
repair."""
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
