"""Runs on the Orin as its account (orin_vr.py sends it; Python 3.8). Prints JSON {adb: whether a server answered,
primary: the public key it asks headsets to trust, extra: its ADB_VENDOR_KEYS paths, headsets: [{serial, name, usb,
browser, devtools}]}. Only the running server's socket is asked: adb's own client would start a server without the
site's key."""
import glob
import json
import os
import socket

ADB_SERVER = ("127.0.0.1", 5037)
META_VENDOR, HUB_CLASS = "2833", "09"
LOOK = ("shell:pm path com.oculus.browser >/dev/null && echo browser; "
        "grep -q chrome_devtools_remote /proc/net/unix && echo devtools; getprop ro.product.model")


def ask(*requests):
    """The adb server's answer to the last of ``requests`` on one connection; None when it refuses one."""
    connection = socket.create_connection(ADB_SERVER, 3)
    for request in requests:
        connection.sendall(b"%04x" % len(request) + request.encode())
        if connection.recv(4) != b"OKAY":
            return None
    answer = b""
    while True:
        chunk = connection.recv(65536)
        if not chunk:
            return answer.decode(errors="replace")
        answer += chunk


def read(path):
    return open(path).read().strip() if os.path.exists(path) else ""


def headsets_on_usb():
    """{serial: product name}."""
    return {read(device + "/serial"): read(device + "/product") for device in glob.glob("/sys/bus/usb/devices/*")
            if read(device + "/idVendor") == META_VENDOR and read(device + "/bDeviceClass") != HUB_CLASS
            and read(device + "/serial")}


def look_at(serial, name, state):
    headset = dict(serial=serial, name=name, usb=state, browser=None, devtools=None)
    if state == "device":
        words = (ask("host:transport:" + serial, LOOK) or "").split()
        model = " ".join(word for word in words if word not in ("browser", "devtools"))
        headset.update(browser="browser" in words, devtools="devtools" in words, name=name or model)
    return headset


def server_environment():
    """The running adb server's environment, {} without one."""
    for pid in os.listdir("/proc"):
        if pid.isdigit() and "fork-server" in read("/proc/%s/cmdline" % pid):
            return dict(item.split("=", 1) for item in open("/proc/%s/environ" % pid).read().split("\0") if "=" in item)
    return {}


usb = headsets_on_usb()
try:
    listed = ask("host:devices")
except OSError:
    listed = None
states = dict(line.split()[:2] for line in (listed or "")[4:].splitlines() if line.strip())
absent = "no_adb" if listed is None else "absent"
headsets = [look_at(serial, usb.get(serial, ""), states.get(serial, absent)) for serial in sorted(set(usb) | set(states))]
environment = server_environment()
home = environment.get("HOME", os.path.expanduser("~"))
print(json.dumps(dict(adb=listed is not None, primary=read(home + "/.android/adbkey.pub"),
                      extra=[path for path in environment.get("ADB_VENDOR_KEYS", "").split(":") if path],
                      headsets=headsets)))
