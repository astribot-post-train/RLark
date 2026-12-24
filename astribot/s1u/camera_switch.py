"""The lock of the vendor's camera driver, in the Pod's camera directory, which the video, power and orin containers
share."""
import contextlib
import fcntl
from pathlib import Path

LOCK = Path("/camera/driver-switch.lock")


@contextlib.contextmanager
def camera_switching():
    """The camera driver's stop and start one at a time across the Pod's containers: a restart's stop is not answered
    with a start before its own, and the video container's revival waits while the orin container patches the driver."""
    with open(LOCK, "w") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        yield
