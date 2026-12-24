"""Runs on the Orin as its account (orin_cameras.py sends it): each camera of /etc/config/camera_info.json on the USB by
its serial, whether the vendor's camera process runs, what the Orbbec SDK last logged, how often the head's stream
stopped in the last hour, the other USB devices and hubs.
Prints one line of JSON."""
import glob
import json
import os
import re
import subprocess
import time

USB = "/sys/bus/usb/devices"
CAMERA_INFO = "/etc/config/camera_info.json"
SDK_LOG = os.path.expanduser("~/Log/OrbbecSDK.log.txt")
SDK_LOG_BYTES = 400000  # of its end
UVCKEEP_LOG = "/tmp/uvckeep.log"  # uvckeep.c's, the one before it beside it
STOPS_SECONDS = 3600
HUB_CLASS = "09"


def read(device, key):
    return open(os.path.join(USB, device, key)).read().strip()


def exists(device, key):
    return os.path.exists(os.path.join(USB, device, key))


def identifier(device):
    return "%s:%s" % (read(device, "idVendor"), read(device, "idProduct"))


def camera(device):
    parts, driver = device.split("."), os.path.join(USB, device + ":1.0", "driver")
    hubs = [".".join(parts[:count]) for count in range(1, len(parts))]
    return dict(path=device, device=int(read(device, "devnum")), speed=int(read(device, "speed")),
                vendor=read(device, "idVendor"), product=read(device, "idProduct"), release=read(device, "bcdDevice"),
                hubs=[identifier(hub) for hub in hubs],
                driver=os.path.basename(os.readlink(driver)) if os.path.exists(driver) else None)


def log_tail():
    """The log's last whole lines."""
    with open(SDK_LOG, "rb") as file:
        start = max(0, os.path.getsize(SDK_LOG) - SDK_LOG_BYTES)
        file.seek(start)
        return file.read().decode(errors="replace").splitlines()[1 if start else 0:]


def seconds_since(stamp, now):
    """How long ago a "month/day time" of the log was, which names no year: 31 December's, read on 1 January, is last
    year's."""
    def at(year):
        return time.mktime(time.strptime("%d/%s" % (year, stamp), "%Y/%m/%d %H:%M:%S"))
    year = time.localtime(now).tm_year
    return round(now - (at(year) if at(year) <= now else at(year - 1)))


def sdk_streams():
    """Seconds since each stream's last line in the SDK's log, and the frame timeouts after color's last; None without a
    log."""
    if not os.path.exists(SDK_LOG):
        return None
    found, now = dict(color=None, depth=None, timeouts=0), time.time()
    for line in reversed(log_tail()):
        stamp = re.match(r"\[(\d\d/\d\d \d\d:\d\d:\d\d)", line)
        if not stamp:
            continue
        for stream in ("color", "depth"):
            if found[stream] is None and "OB_SENSOR_%s Streaming" % stream.upper() in line:
                found[stream] = seconds_since(stamp[1], now)
        if found["color"] is None and "Wait for frame timeout" in line:
            found["timeouts"] += 1
    return found


def stops():
    """How often in the last hour the head's stream stopped on a USB error and uvckeep.c brought it back."""
    since = time.strftime("%Y-%m-%d %H:%M:%S", time.localtime(time.time() - STOPS_SECONDS))
    return sum(": brought back " in line and line[:len(since)] >= since
               for path in glob.glob(UVCKEEP_LOG + "*") for line in open(path))


names = {serial: name for name, serial in json.load(open(CAMERA_INFO)).items()}
cameras, others, hubs = {}, [], []
for device in sorted(os.listdir(USB)):
    if exists(device, "serial") and read(device, "serial") in names:
        cameras[names[read(device, "serial")]] = camera(device)
    elif ":" in device or device.startswith("usb"):  # an interface, a root hub
        continue
    elif read(device, "bDeviceClass") == HUB_CLASS:
        hubs.append("%s %s" % (device, identifier(device)))
    else:
        product = read(device, "product") if exists(device, "product") else ""
        others.append("%s %s %s" % (device, identifier(device), product))
process = subprocess.run(["pgrep", "-f", "astribot_camera_main"], stdout=subprocess.DEVNULL).returncode == 0
print(json.dumps(dict(cameras=cameras, process=process, sdk=sdk_streams(), stops=stops(), others=others, hubs=hubs,
                      serials={name: serial for serial, name in names.items()})))
