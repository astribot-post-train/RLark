"""Runs on the Orin as its account (orin_cameras.py sends it): usb_reset.py CAMERA..., the vendor's names of the cameras to
reset. Each one's serial number is from /etc/config/camera_info.json, its device reset through usbfs.
Prints JSON {reset: {NAME: "bus BBB dev DDD"}, failed: {NAME: why it refused}}; one not on the bus is in neither."""
import fcntl
import json
import sys
import time
from pathlib import Path

USB = Path("/sys/bus/usb/devices")
DEVICE = "/dev/bus/usb/%03d/%03d"
CAMERA_INFO = "/etc/config/camera_info.json"
USBDEVFS_RESET = 0x5514
RETURN_SECONDS = 15  # a camera that its reset makes re-enumerate is on the bus again within this long


def place(serial):
    """(bus, device number) of the camera ``serial``, None while it is not on the bus."""
    for device in USB.iterdir():
        try:
            if (device / "serial").read_text().strip() == serial:
                return int((device / "busnum").read_text()), int((device / "devnum").read_text())
        except OSError:  # it has no serial, or went from the bus under the read
            continue
    return None


def reset(serial):
    """("reset", where it is) or ("failed", why it refused) of the camera ``serial``, None for one not on the bus."""
    before, refused = place(serial), None
    if not before:
        return None
    try:
        with open(DEVICE % before, "wb") as node:
            fcntl.ioctl(node, USBDEVFS_RESET)
    except OSError as error:  # also said of a camera that dropped off the bus under its reset
        refused = error.strerror
    for _ in range(RETURN_SECONDS):
        time.sleep(1)
        now = place(serial)
        if now and (not refused or now != before):  # another number: it was reset, whatever the kernel said
            return "reset", "bus %03d dev %03d" % now
    return ("failed", refused) if now else None


serials = json.load(open(CAMERA_INFO))
done = dict(reset={}, failed={})
for name in sys.argv[1:]:
    outcome = reset(serials.get(name))
    if outcome:
        done[outcome[0]][name] = outcome[1]
print(json.dumps(done))
