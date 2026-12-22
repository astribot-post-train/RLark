"""Runs on the Orin as its account (orin_cameras.py sends it): usb_reset.py CAMERA..., the vendor's names of the cameras to
reset. Each one's serial number is from /etc/config/camera_info.json, its device reset through usbfs.
Prints "NAME bus BBB dev DDD" for one reset, "NAME failed WHY" for one that refused it, nothing for one not on the bus."""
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


def reset(name, serial):
    before, refused = place(serial), None
    if not before:
        return
    try:
        with open(DEVICE % before, "wb") as node:
            fcntl.ioctl(node, USBDEVFS_RESET)
    except OSError as error:  # also said of a camera that dropped off the bus under its reset
        refused = error.strerror
    for _ in range(RETURN_SECONDS):
        time.sleep(1)
        now = place(serial)
        if now and (not refused or now != before):  # another number: it was reset, whatever the kernel said
            print("%s bus %03d dev %03d" % (name, *now))
            return
    if now:
        print("%s failed %s" % (name, refused))


serials = json.load(open(CAMERA_INFO))
for name in sys.argv[1:]:
    reset(name, serials.get(name))
