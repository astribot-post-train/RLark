"""Camera USB reset, hub port repower, facts and diagnosis on the Orin (orin.py)."""
import json
import os
import time
from pathlib import Path

# The robot's cameras' USB vendors (Orbbec: head and torso; Intel: the wrists' RealSense), whose devices the account
# may reset; how often the camera service's request is looked for, and where (the Pod's shared directory).
CAMERA_VENDORS, WATCH_SECONDS, CAMERAS = ("2bc5", "8086"), 5, "/camera"
PERIOD_SECONDS = 60
REPOWER_SECONDS, FOUND_SECONDS = 3, 20

# Run on the Orin as its account with the vendor's names of the cameras to reset: each one's serial number from
# /etc/config/camera_info.json, reset through usbfs (USBDEVFS_RESET); prints "NAME bus BBB dev DDD".
USB_RESET = ("import fcntl, glob, json, os, sys\n"
             "info = json.load(open(\"/etc/config/camera_info.json\"))\n"
             "for name in sys.argv[1:]:\n"
             "    for d in glob.glob(\"/sys/bus/usb/devices/*\"):\n"
             "        s = os.path.join(d, \"serial\")\n"
             "        if os.path.exists(s) and open(s).read().strip() == info.get(name):\n"
             "            r = lambda n: int(open(os.path.join(d, n)).read())\n"
             "            try:\n"
             "                with open(\"/dev/bus/usb/%03d/%03d\" % (r(\"busnum\"), r(\"devnum\")), \"wb\") as f:\n"
             "                    fcntl.ioctl(f, 0x5514)\n"
             "            except OSError as e:\n"
             "                print(\"%s failed %s\" % (name, e.strerror))\n"
             "                continue\n"
             "            print(\"%s bus %03d dev %03d\" % (name, r(\"busnum\"), r(\"devnum\")))\n")

# Run on the Orin as root: power-cycles every empty hub port and any wedged camera port passed as arguments.
USB_REPOWER = r"""import fcntl, os, struct, sys, time
USB = "/sys/bus/usb/devices"
read = lambda device, key: open(os.path.join(USB, device, key)).read().strip()
empty = [(hub, port) for hub in sorted(os.listdir(USB)) if ":" not in hub and not hub.startswith("usb")
         and read(hub, "bDeviceClass") == "09" for port in range(1, int(read(hub, "maxchild")) + 1)
         if not os.path.exists(os.path.join(USB, "%s.%d" % (hub, port)))]
empty += [(path.rsplit(".", 1)[0], int(path.rsplit(".", 1)[1])) for path in sys.argv[1:] if "." in path]
for request in (1, 3):  # CLEAR_FEATURE, SET_FEATURE
    for hub, port in empty:
        node = os.open("/dev/bus/usb/%03d/%03d" % (int(read(hub, "busnum")), int(read(hub, "devnum"))), os.O_RDWR)
        try:
            fcntl.ioctl(node, 0xC0185500, struct.pack("@BBHHHIP", 0x23, request, 8, port, 0, 1000, 0))
        except OSError as error:
            print("%s.%d %s" % (hub, port, error.strerror))
        os.close(node)
    time.sleep(SECONDS)
print("repowered " + " ".join("%s.%d" % place for place in empty))
""".replace("SECONDS", str(REPOWER_SECONDS))

# Run on the Orin as its account (python3 -): each camera of /etc/config/camera_info.json on the USB by serial,
# whether the vendor's camera process runs, Orbbec SDK log status, other USB devices and hubs; one line of JSON.
CAMERA_FACTS = r"""import json, os, re, subprocess, time
USB = "/sys/bus/usb/devices"
names = {serial: name for name, serial in json.load(open("/etc/config/camera_info.json")).items()}
read = lambda device, key: open(os.path.join(USB, device, key)).read().strip()
cameras, others = {}, []
for device in sorted(os.listdir(USB)):
    known = os.path.exists(os.path.join(USB, device, "serial")) and read(device, "serial") in names
    if ":" not in device and not device.startswith("usb") and read(device, "bDeviceClass") != "09" and not known:
        product = os.path.join(USB, device, "product")
        others.append("%s %s:%s %s" % (device, read(device, "idVendor"), read(device, "idProduct"),
                                       read(device, "product") if os.path.exists(product) else ""))
    if known:
        parts, driver = device.split("."), os.path.join(USB, device + ":1.0", "driver")
        cameras[names[read(device, "serial")]] = dict(
            path=device, device=int(read(device, "devnum")), speed=int(read(device, "speed")), vendor=read(device, "idVendor"),
            product=read(device, "idProduct"), release=read(device, "bcdDevice"),
            hubs=["%s:%s" % (read(hub, "idVendor"), read(hub, "idProduct")) for hub in (".".join(parts[:i]) for i in range(1, len(parts)))],
            driver=os.path.basename(os.readlink(driver)) if os.path.exists(driver) else None)
sdk, log = None, os.path.expanduser("~/Log/OrbbecSDK.log.txt")
if os.path.exists(log):
    sdk, now = dict(color=None, depth=None, timeouts=0), time.time()
    with open(log, "rb") as file:
        start = max(0, os.path.getsize(log) - 400000)
        file.seek(start)
        lines = file.read().decode(errors="replace").splitlines()[1 if start else 0:]  # from the first whole line
    for line in reversed(lines):
        stamp = re.match(r"\[(\d\d/\d\d \d\d:\d\d:\d\d)", line)
        if not stamp:
            continue
        at = lambda year: time.mktime(time.strptime("%d/%s" % (year, stamp[1]), "%Y/%m/%d %H:%M:%S"))
        for stream in ("color", "depth"):
            if sdk[stream] is None and "OB_SENSOR_%s Streaming" % stream.upper() in line:
                year = time.localtime(now).tm_year
                sdk[stream] = round(now - (at(year) if at(year) <= now else at(year - 1)))  # 31 December's on 1 January
        sdk["timeouts"] += sdk["color"] is None and "Wait for frame timeout" in line
process = subprocess.run(["pgrep", "-f", "astribot_camera_main"], stdout=subprocess.DEVNULL).returncode == 0
hubs = sorted("%s %s:%s" % (device, read(device, "idVendor"), read(device, "idProduct")) for device in os.listdir(USB)
              if ":" not in device and not device.startswith("usb") and read(device, "bDeviceClass") == "09")
print(json.dumps(dict(cameras=cameras, process=process, sdk=sdk, others=others, hubs=hubs,
                      serials={name: serial for serial, name in names.items()})))
"""


def watch_cameras(orin):
    """The camera service's requests, and every minute where the cameras are on the USB."""
    located = -PERIOD_SECONDS
    while True:
        time.sleep(WATCH_SECONDS)
        try:
            camera_pass(orin)
            if time.monotonic() - located >= PERIOD_SECONDS:
                located = time.monotonic()
                camera_facts(orin)
        except Exception as error:  # the Orin or the cluster away: looked at again
            print("Cameras on the Orin: %s: %s" % (type(error).__name__, error), flush=True)


def camera_pass(orin):
    """One look at the camera service's requests, each done once whatever comes of it, its result beside it."""
    for action, do in (("reset", reset_cameras), ("diagnose", diagnose_cameras)):
        try:
            request = json.loads(Path(CAMERAS + "/%s-request" % action).read_text())
        except (OSError, ValueError):  # none, or being written
            continue
        if request["id"] == orin.camera.get(action, {}).get("id"):
            continue
        try:
            done = do(orin, request["cameras"])
        except Exception as error:  # ssh timed out (a reset hung on a wedged device), the cluster away
            failed = "%s: %s" % (type(error).__name__, error)
            done = dict(ok=False, detail=failed) if action == "reset" else dict(
                cameras=dict.fromkeys(request["cameras"], "Orin 没有回答（%s）" % failed))
        done = orin.camera[action] = dict(done, id=request["id"], finished_at=time.time())
        Path(CAMERAS + "/%s-result.new" % action).write_text(json.dumps(done, ensure_ascii=False) + "\n")
        os.replace(CAMERAS + "/%s-result.new" % action, CAMERAS + "/%s-result" % action)
        print("Camera %s on the Orin (%s): %s" % (action, ", ".join(request["cameras"]), done.get("detail") or done["cameras"]), flush=True)


def reset_cameras(orin, names):
    """Reset the USB devices of ``names`` through usbfs as the Orin's account; for any camera missing or refusing
    reset, power-cycle empty/wedged hub ports as root and wait for it to return."""
    known, _ = orin.known()
    if known is None:
        return dict(ok=False, detail="the Orin's host key is not trusted yet")
    done = orin.ssh(known, "python3 -c '%s' %s" % (USB_RESET, " ".join(names)))
    if done.returncode:
        return dict(ok=False, detail=done.stderr.decode(errors="replace").strip().splitlines()[-1][-200:])
    lines = done.stdout.decode().splitlines()
    failed = {line.split(" ")[0]: line.split(" failed ", 1)[1] for line in lines if " failed " in line}
    devices = [line for line in lines if " failed " not in line]
    reset = [name for name in names if any(line.startswith(name + " ") for line in devices)]
    missing, repowered = [name for name in names if name not in reset and name not in failed], []
    if missing or failed:
        before = (camera_facts(orin) or {}).get("cameras", {})
        wedged = {name: before[name] for name in failed if name in before}
        orin.upload(known, "~/rl/.s1u-usb-repower.py", USB_REPOWER.encode())
        said = orin.sudo(known, "python3 ~%s/rl/.s1u-usb-repower.py %s" % (
            orin.user, " ".join(camera["path"] for camera in wedged.values())))
        back, until = [], time.monotonic() + FOUND_SECONDS  # a camera takes seconds to be on the bus again
        while len(back) < len(missing) + len(wedged) and time.monotonic() < until:
            time.sleep(3)
            found = (camera_facts(orin) or {}).get("cameras", {})
            back = [name for name in missing if name in found] + [
                name for name, camera in wedged.items() if name in found and found[name]["device"] != camera["device"]]
        repowered = ["%s; back on the bus: %s" % (
            said.stdout.decode().strip().replace("\n", ", ")[-300:] or "ports not repowered", ", ".join(back) or "none")]
        reset, missing = reset + back, [name for name in missing if name not in back]
        failed = {name: why for name, why in failed.items() if name not in back}
    return dict(ok=not missing and not failed, reset=reset, missing=missing, failed=failed, detail="; ".join(
        (["reset ok " + ", ".join(devices)] if devices else []) + repowered + (["no USB device of " + ", ".join(missing)] if missing else [])
        + ["%s: %s" % item for item in failed.items()]))


def camera_facts(orin):
    """The cameras' facts on the Orin (CAMERA_FACTS), each one's place on the USB written for the camera service;
    None when the Orin does not answer."""
    if not orin.kept or not orin.kept["key"]:
        return None
    done = orin.ssh(orin.kept["key"], "python3 -", CAMERA_FACTS.encode())
    if done.returncode:
        return None
    facts = json.loads(done.stdout)
    Path(CAMERAS + "/usb.new").write_text(json.dumps({name: {key: camera[key] for key in ("path", "device", "speed", "hubs", "product", "release")}
                                                      for name, camera in facts["cameras"].items()}) + "\n")
    os.replace(CAMERAS + "/usb.new", CAMERAS + "/usb")
    return facts


def diagnose_cameras(orin, names):
    """{cameras: {name: what the Orin shows of it, in a line}}."""
    facts = camera_facts(orin)
    if facts is None:
        return dict(cameras=dict.fromkeys(names, "Orin 没有回答"))
    said = {}
    for name in names:
        camera, sdk = facts["cameras"].get(name), facts["sdk"]
        lines = ["在 USB %s（%dM，经 %d 级 hub）" % (camera["path"], camera["speed"], len(camera["hubs"])) if camera
                 else "USB 上没有它（camera_info.json 的序列号 %s；USB 上的其它设备：%s；hub：%s）" % (
                     facts["serials"].get(name, "没有这一项"), "、".join(facts["others"]) or "无", "、".join(facts["hubs"]) or "无"),
                 "厂商相机进程%s" % ("在跑" if facts["process"] else "不在")]
        # The SDK's own log: a stream line every 5 s while it streams.
        orbbec = camera and camera["vendor"] == "2bc5" and camera["driver"] == "usbfs"
        if orbbec and sdk is None:
            lines.append("Orbbec SDK：没有日志")
        elif orbbec:
            color, depth = (sdk[stream] is not None and sdk[stream] <= 10 for stream in ("color", "depth"))
            if depth and not color:
                lines.append("Orbbec SDK：彩色停了（%s），深度仍在，之后等帧超时 %d 次" % (
                    "%d 秒前" % sdk["color"] if sdk["color"] is not None else "日志尾部没有它", sdk["timeouts"]))
            else:
                lines.append("Orbbec SDK：" + ("彩色和深度都有帧" if color and depth else "深度停了，彩色仍在" if color else "彩色和深度都停了"))
        said[name] = "；".join(lines)
    return dict(cameras=said)
