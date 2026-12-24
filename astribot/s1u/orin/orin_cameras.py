"""Camera USB reset, hub port repower, facts and diagnosis on the Orin (orin.py); the programs they run there are in
remote/."""
import json
import time
from pathlib import Path

import kube

# The robot's cameras' USB vendors (Orbbec: head and torso; Intel: the wrists' RealSense), whose devices the account
# may reset; how often the camera service's request is looked for, and where (the Pod's shared directory).
CAMERA_VENDORS, WATCH_SECONDS, CAMERAS = ("2bc5", "8086"), 5, "/camera"
PERIOD_SECONDS = 60
HERE = Path(__file__).resolve().parent
FOUND_SECONDS = 20  # a camera whose port got its power anew is on the bus again within this long
ORBBEC = CAMERA_VENDORS[0]
HEAD = "head_rgbd"  # the camera whose stream uvckeep.c keeps
STREAMING_SECONDS = 10  # the Orbbec SDK logs a line of each stream every 5 s while it streams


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
        kube.replace(CAMERAS + "/%s-result" % action, json.dumps(done, ensure_ascii=False) + "\n")
        print("Camera %s on the Orin (%s): %s" % (action, ", ".join(request["cameras"]), done.get("detail") or done["cameras"]),
              flush=True)


def reset_cameras(orin, names):
    """Reset the USB devices of ``names`` as the Orin's account; for any camera missing or refusing the reset, give its
    hub port its power anew and wait for it to return."""
    known, _ = orin.trust.known()
    if known is None:
        return dict(ok=False, detail="the Orin's host key is not trusted yet")
    done = orin.login.run(known, "remote/usb_reset.py", *names)
    if done.returncode:
        return dict(ok=False, detail=done.stderr.decode(errors="replace").strip().splitlines()[-1][-200:])
    lines = done.stdout.decode().splitlines()
    failed = {line.split(" ")[0]: line.split(" failed ", 1)[1] for line in lines if " failed " in line}
    devices = [line for line in lines if " failed " not in line]
    reset = [name for name in names if any(line.startswith(name + " ") for line in devices)]
    missing = [name for name in names if name not in reset and name not in failed]
    detail = ["reset ok " + ", ".join(devices)] if devices else []
    unanswering = []
    if missing or failed:
        said, back, unanswering = repower(orin, known, missing, failed)
        detail.append("%s; back on the bus: %s" % (said or "ports not repowered", ", ".join(back) or "none"))
        reset += back
        missing = [name for name in missing if name not in back]
        failed = {name: why for name, why in failed.items() if name not in back}
    if missing:
        detail.append("no USB device of " + ", ".join(missing))
    detail += ["%s: %s" % item for item in failed.items()]
    return dict(ok=not missing and not failed, reset=reset, missing=missing, failed=failed,
                unanswering=unanswering, detail="; ".join(detail))


def repower(orin, key, missing, failed):
    """Power-cycle, as root, the hubs' empty ports (a ``missing`` camera is on one) and those of the cameras that
    ``failed`` to reset: (what the Orin said, the cameras on the bus again within FOUND_SECONDS, the ports that are connected
    to something that still is not on the bus)."""
    before = (camera_facts(orin) or {}).get("cameras", {})
    wedged = {name: before[name] for name in failed if name in before}
    orin.login.upload(key, "~/rl/.s1u-usb-repower.py", (HERE / "remote/usb_repower.py").read_bytes())
    said = orin.login.sudo(key, "python3 ~%s/rl/.s1u-usb-repower.py %s" % (
        orin.login.user, " ".join(camera["path"] for camera in wedged.values())))
    said = said.stdout.decode().strip()
    back, found, until = [], {}, time.monotonic() + FOUND_SECONDS
    while len(back) < len(missing) + len(wedged) and time.monotonic() < until:
        time.sleep(3)
        found = (camera_facts(orin) or {}).get("cameras", {})
        back = [name for name in missing if name in found]
        back += [name for name, camera in wedged.items()  # one on the bus anew has another device number
                 if name in found and found[name]["device"] != camera["device"]]
    late = [camera["path"] for camera in found.values()]
    unanswering = [port for port in said.partition("\nunanswering ")[2].split() if port not in late]
    return said.replace("\n", ", ")[-300:], back, unanswering


def camera_facts(orin):
    """The cameras' facts on the Orin (remote/camera_facts.py), each one's place on the USB, and the head's stops of the
    last hour, written for the camera service; None when the Orin does not answer."""
    if not orin.trust.key:
        return None
    done = orin.login.run(orin.trust.key, "remote/camera_facts.py")
    if done.returncode:
        return None
    facts = json.loads(done.stdout)
    places = {name: {key: camera[key] for key in ("path", "device", "speed", "hubs", "product", "release")}
              for name, camera in facts["cameras"].items()}
    if HEAD in places:
        places[HEAD]["stops"] = facts["stops"]
    kube.replace(CAMERAS + "/usb", json.dumps(places) + "\n")
    return facts


def diagnose_cameras(orin, names):
    """{cameras: {name: what the Orin shows of it, in a line}}."""
    facts = camera_facts(orin)
    if facts is None:
        return dict(cameras=dict.fromkeys(names, "Orin 没有回答"))
    process = "厂商相机进程%s" % ("在跑" if facts["process"] else "不在")
    said = {}
    for name in names:
        camera = facts["cameras"].get(name)
        lines = [on_usb(camera) if camera else off_usb(name, facts), process]
        if camera and camera["vendor"] == ORBBEC and camera["driver"] == "usbfs":  # held by the SDK, not by UVC
            lines.append("Orbbec SDK：" + sdk_streams(facts["sdk"]))
        said[name] = "；".join(lines)
    return dict(cameras=said)


def on_usb(camera):
    return "在 USB %s（%dM，经 %d 级 hub）" % (camera["path"], camera["speed"], len(camera["hubs"]))


def off_usb(name, facts):
    return "USB 上没有它（camera_info.json 的序列号 %s；USB 上的其它设备：%s；hub：%s）" % (
        facts["serials"].get(name, "没有这一项"), "、".join(facts["others"]) or "无", "、".join(facts["hubs"]) or "无")


def sdk_streams(sdk):
    """What the SDK's own log says of the head's two streams (``sdk``: remote/camera_facts.py's, None without a log)."""
    if sdk is None:
        return "没有日志"
    color, depth = (sdk[stream] is not None and sdk[stream] <= STREAMING_SECONDS for stream in ("color", "depth"))
    if color and depth:
        return "彩色和深度都有帧"
    if color:
        return "深度停了，彩色仍在"
    if not depth:
        return "彩色和深度都停了"
    last = "%d 秒前" % sdk["color"] if sdk["color"] is not None else "日志尾部没有它"
    return "彩色停了（%s），深度仍在，之后等帧超时 %d 次" % (last, sdk["timeouts"])
