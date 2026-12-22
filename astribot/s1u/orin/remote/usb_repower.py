"""Runs on the Orin as root (orin_cameras.py places it): usb_repower.py [USB_PATH...] power-cycles every empty hub port and
the port of each device given (a wedged camera). Prints the ports that refused, then "repowered PORT...", then
"unanswering PORT..." when ports are connected and yet without a device: a link that trains and carries nothing.
"""
import ctypes
import fcntl
import os
import struct
import sys
import time

USB = "/sys/bus/usb/devices"
OFF_SECONDS = 3
USBDEVFS_CONTROL = 0xC0185500
CLEAR_FEATURE, SET_FEATURE, PORT_POWER = 1, 3, 8
GET_STATUS, PORT_CONNECTION = 0, 1
HUB_CLASS, TO_PORT, FROM_PORT = "09", 0x23, 0xA3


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


def control(hub, port, kind, request, value, size=0):
    """The ``size`` bytes the hub answered a control transfer for its ``port`` with: zeros when it refused it."""
    answer = ctypes.create_string_buffer(4)
    node = os.open("/dev/bus/usb/%03d/%03d" % (int(read(hub, "busnum")), int(read(hub, "devnum"))), os.O_RDWR)
    try:
        fcntl.ioctl(node, USBDEVFS_CONTROL, struct.pack("@BBHHHIP", kind, request, value, port, size, 1000,
                                                        ctypes.addressof(answer)))
    except OSError as error:
        print("%s.%d %s" % (hub, port, error.strerror))
    os.close(node)
    return answer.raw[:size]


ports = empty_ports() + [port_of(path) for path in sys.argv[1:] if "." in path]
for request in (CLEAR_FEATURE, SET_FEATURE):
    for hub, port in ports:
        control(hub, port, TO_PORT, request, PORT_POWER)
    time.sleep(OFF_SECONDS)
print("repowered " + " ".join("%s.%d" % place for place in ports))
unanswering = ["%s.%d" % (hub, port) for hub, port in empty_ports()
               if control(hub, port, FROM_PORT, GET_STATUS, 0, 4)[0] & PORT_CONNECTION]
if unanswering:
    print("unanswering " + " ".join(unanswering))
