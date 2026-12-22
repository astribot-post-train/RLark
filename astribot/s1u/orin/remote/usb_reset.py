"""Runs on the Orin as its account (orin_cameras.py sends it): usb_reset.py CAMERA..., the vendor's names of the cameras to
reset. Each one's serial number is from /etc/config/camera_info.json, its device reset through usbfs.
Prints "NAME bus BBB dev DDD", or "NAME failed WHY"."""
import fcntl
import json
import sys
from pathlib import Path

USB = Path("/sys/bus/usb/devices")
DEVICE = "/dev/bus/usb/%03d/%03d"
CAMERA_INFO = "/etc/config/camera_info.json"
USBDEVFS_RESET = 0x5514


def place(device):
    return int((device / "busnum").read_text()), int((device / "devnum").read_text())


def reset(name, device):
    try:
        with open(DEVICE % place(device), "wb") as node:
            fcntl.ioctl(node, USBDEVFS_RESET)
    except OSError as error:
        print("%s failed %s" % (name, error.strerror))
        return
    print("%s bus %03d dev %03d" % (name, *place(device)))  # read anew: it may be back under another number


serials = json.load(open(CAMERA_INFO))
for name in sys.argv[1:]:
    for device in USB.iterdir():
        serial = device / "serial"
        if serial.exists() and serial.read_text().strip() == serials.get(name):
            reset(name, device)
