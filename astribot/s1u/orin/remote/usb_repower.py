"""Runs on the Orin as root (orin_cameras.py places it): usb_repower.py [USB_PATH...] power-cycles every empty hub port and
the port of each device given (a wedged camera). Prints the ports that refused, then "repowered PORT...".
"""
import fcntl
import os
import struct
import sys
import time

USB = "/sys/bus/usb/devices"
OFF_SECONDS = 3
USBDEVFS_CONTROL = 0xC0185500
CLEAR_FEATURE, SET_FEATURE, PORT_POWER = 1, 3, 8
HUB_CLASS, TO_PORT = "09", 0x23


def read(device, key):
    return open(os.path.join(USB, device, key)).read().strip()


def empty_ports():
    hubs = [device for device in sorted(os.listdir(USB))
            if ":" not in device and not device.startswith("usb") and read(device, "bDeviceClass") == HUB_CLASS]
    return [(hub, port) for hub in hubs for port in range(1, int(read(hub, "maxchild")) + 1)
            if not os.path.exists(os.path.join(USB, "%s.%d" % (hub, port)))]


def port_of(path):
    hub, port = path.rsplit(".", 1)
    return hub, int(port)


def switch(hub, port, request):
    node = os.open("/dev/bus/usb/%03d/%03d" % (int(read(hub, "busnum")), int(read(hub, "devnum"))), os.O_RDWR)
    try:
        fcntl.ioctl(node, USBDEVFS_CONTROL, struct.pack("@BBHHHIP", TO_PORT, request, PORT_POWER, port, 0, 1000, 0))
    except OSError as error:
        print("%s.%d %s" % (hub, port, error.strerror))
    os.close(node)


ports = empty_ports() + [port_of(path) for path in sys.argv[1:] if "." in path]
for request in (CLEAR_FEATURE, SET_FEATURE):
    for hub, port in ports:
        switch(hub, port, request)
    time.sleep(OFF_SECONDS)
print("repowered " + " ".join("%s.%d" % place for place in ports))
