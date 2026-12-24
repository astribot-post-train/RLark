#!/bin/sh
# Generated from astribot/s1u/orin/release_entry.sh and the programs it runs (orin.py --release-entry).
set -eu
: "${SUDO_USER:?run through sudo}"

camera_timestamps() {
  sudo -Hu "$SUDO_USER" python3 - "$@" <<'END_OF_PROGRAM'
"""Runs on an S1U Orin as its account (orin.py sends it on ssh's standard input): each camera frame stamped with when it
was taken, the head and wrist cameras on the configuration the Addon declares, the head's stream kept over USB errors.

The vendor's camera library (libastribot_camera_lib.so, no source) stamps a UVC frame with its receive time minus 50 ms
and drops the kernel's buffer time. The patch, made against its decompiled V4l2UvcCamera::captureOnce, calls ROUTINE,
placed in the code segment's zero padding, instead: the kernel's first-packet time on the wall clock, and for camera id
9 (the head's Femto Bolt, which holds a frame about 57 ms before sending it) 57 ms earlier. The head runs the
configuration file the Addon declares (orin.py): HEAD_SDK, color and depth through the Orbbec SDK, whose depth engine
runs on the host and whose frames the patch does not stamp; or the vendor's color-only UVC head_depth_camera_color.yaml,
stamped like the other cameras. HEAD_SDK is ours: the vendor's head_depth_camera.yaml is that on some robots and
color-only UVC on others. The wrists' D405 color streams at 1280x720, without its depth, and the camera does not
sharpen it (the vendor's color is 640x360 with depth and sharpness 100). The vendor's start scripts load the stream
keeper (uvckeep.c) into the driver, unless the Addon's headStreamKeeper is off.

    python3 - apply HEAD_CONFIG [uvckeep]
    python3 - restore

apply stops the camera driver and leaves it stopped: RLark's camera container starts it once the keeper lets go of the
driver lock (camera_switch.py), so nothing starts it twice. restore, run when the Addon leaves the robot and that
container with it, leaves it stopped too: remote/start_vendor.sh starts it the vendor's way.
"""
import contextlib
import fcntl
import hashlib
import json
import os
import re
import shutil
import struct
import subprocess
import sys
import time
from pathlib import Path

DRIVER = Path.home() / "astribot_workspace/astribot_device_driver/astribot_camera_abs"
LIBRARY = DRIVER / "astribot_camera/lib/libastribot_camera_lib.so"
CONFIG = DRIVER / "astribot_camera/config/camera_config/camera_config.yaml"
SCRIPTS = Path.home() / "astribot_workspace/astribot_scripts/scripts/debug_scripts"
KEPT = Path.home() / "rl/camera-timestamps"  # the vendor's files as they were
# The head camera's stream keeper (uvckeep.c) as orin_payloads.py uploads it, and where the start scripts load it from.
UPLOADED, UVCKEEP = KEPT.parent / ".uvckeep.so", KEPT / "uvckeep.so"
WRITTEN = KEPT / "written.json"  # the md5 of each file as apply left it, by its name in KEPT
HEAD_DEPTH, HEAD_COLOR = "head_depth_camera.yaml", "head_depth_camera_color.yaml"
HEAD_SDK = "rlark_head_color_depth.yaml"
# The vendor's color and depth configuration of the head, as its robots that still stream the head through the SDK have
# it.
HEAD_SDK_CONFIG = """Location: "Head"
CameraModel: "orbbec_bolt"
CameraType: 3
SerialNumber: "CL8M84100H0"
ColorInputFormat: "MJPEG"
ColorOutputFormat: "RGB"
DepthInputFormat: "Y16"
DepthOutputFormat: "Y16"
Fps: 30
Resolution:
    color: [1280, 720]
    depth: [640, 576]
"""
# ldr w10,[x0,#16] (the camera's id_); clock_gettime REALTIME and MONOTONIC; x1 = the frame's v4l2 time [sp,#0x70] +
# (REALTIME - MONOTONIC) in us; if w10 == 9: x1 -= 57000; ret.
ROUTINE = bytes.fromhex(
    "0a1040b9e93b40f9ff8300d1200080d2e1030091280e80d2010000d4000080d2e1430091280e80d2010000d4e20f40a9e41741a9ff830091"
    "840002cba50003cb064888d2e601a0f2847c069b067d80d2a50cc69a8400058b2101048b5f2500716100005406d59bd2210006cbc0035fd6")
CALL = bytes.fromhex("e12f40f9e0699892")  # ldr x1,[sp,#88]; mov x0,#-50000: the vendor's receive time - 50 ms
# The vendor's builds: their md5 -> (the call's offset in captureOnce, ROUTINE's offset, the patched library's md5).
BUILDS = {
    "48735b628473ba1200b183bbd16cea1a": (0x2836b0, 0x32e630, "935c88b5fbfa5d2902a1b360e05b0c63"),
    "3430c5111481c7d8e698c2dff0b19fab": (0x28a63c, 0x339330, "512bebe9ddcc0f82aa4b29a26c4b1948"),
    "aaf9d850e19b71024e1c30bd35ecf2a3": (0x28467c, 0x330bc0, "dde12657fd17e4f4b8f5f16dae59a7b6"),
}
PATCHED = {patched for _, _, patched in BUILDS.values()}
# The wrists' D405 color files, the model's settings and the camera parameters the vendor's start scripts install: the
# driver takes a wrist's color size from those parameters, its compress process from the color file, so both carry it
# (one larger than the other locks the compress process up). At 1280x720 the vendor's sharpness 100 turns the sensor's
# noise, no longer averaged by the 640x360 scaling, into grain: no sharpening (0).
WRIST_FILES = ["per_camera_config/%s_hand_camera_color.yaml" % side for side in ("left", "right")]
D405 = "vendor_camera_config/realsense_D405.yaml"
PARAMETERS = [SCRIPTS.parents[1] / ("camera_params/astribot_camera_parameter_%s.json" % mode)
              for mode in ("low", "high")]
# The driver runs every camera's capture and publish on the same two CPUs, so with the wrists' depth at 1280x720 as
# well it falls behind and the kernel drops most wrist frames; without their depth the color holds 30 fps. The D405
# takes any color size while its depth does not stream: the wrists' depth entries leave the camera list.
WRIST_DEPTH = re.compile(r'  - id: \d+\n    location: "\w+"\n'
                         r'    config_file: "(?:left|right)_hand_camera_depth\.yaml"\n')
WRIST_WIDTH, WRIST_HEIGHT = 1280, 720
WRIST = "%dx%d" % (WRIST_WIDTH, WRIST_HEIGHT)
STARTS = [SCRIPTS / ("debug_%s_camera.sh" % mode) for mode in ("low", "high")]
USBDEVFS_RESET = 0x5514
PRELOAD = re.compile(rb"^export LD_PRELOAD=.*\n", re.M)  # never the vendor's: ours, from an apply cut short
# Each file the keeper changes and the name of the vendor's original in KEPT.
FILES = {LIBRARY: "libastribot_camera_lib.vendor.so", CONFIG: "camera_config.vendor.yaml",
         **{CONFIG.parent / name: name.replace("/", ".") for name in [*WRIST_FILES, D405]},
         **{path: "camera_params." + path.name for path in PARAMETERS},
         **{path: path.name for path in STARTS}}


def md5(path):
    return hashlib.md5(path.read_bytes()).hexdigest()


def patch(data, call, routine):
    """The vendor library ``data`` calling ROUTINE at ``routine`` from ``call``, the first PT_LOAD grown to hold it."""
    data = bytearray(data)
    end = routine + len(ROUTINE)
    if data[call:call + len(CALL)] != CALL or any(data[struct.unpack_from("<Q", data, 0x60)[0]:end]):
        sys.exit("the vendor library is not laid out as its build says")
    struct.pack_into("<QQ", data, 0x60, end, end)  # p_filesz, p_memsz
    struct.pack_into("<II", data, call, 0x94000000 | (routine - call) >> 2, 0xD2800000)  # bl ROUTINE; mov x0, #0
    data[routine:end] = ROUTINE
    return bytes(data)


def replace(path, data):
    staged = path.with_name(path.name + ".rlark")
    staged.write_bytes(data)
    if path.exists():
        shutil.copymode(path, staged)  # the start scripts are programs
    os.replace(staged, path)  # the running driver keeps the file it mapped


def stop_driver():
    subprocess.run(["bash", str(SCRIPTS / "debug_stop_camera.sh")],
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def stop():
    """The vendor's stop, then a USB reset of the Bolt: the Orbbec SDK leaves it bound to uvcvideo without its video
    devices, and it does not re-enumerate by itself. A UVC driver started before they are back runs without the head."""
    stop_driver()
    for device in Path("/sys/bus/usb/devices").iterdir():
        if (device / "product").exists() and "Femto Bolt" in (device / "product").read_text():
            place = tuple(int((device / name).read_text()) for name in ("busnum", "devnum"))
            # The device is the account's by the cameras' USB rule. One re-enumerating by itself is gone already
            # (ENODEV): it comes back as well.
            with contextlib.suppress(OSError), open("/dev/bus/usb/%03d/%03d" % place, "wb") as usb:
                fcntl.ioctl(usb, USBDEVFS_RESET)
    for _ in range(30):
        if list(Path("/dev/v4l/by-id").glob("*Femto_Bolt*")):
            return
        time.sleep(1)
    sys.exit("the head camera did not come back as a video device after its USB reset")


def original(path):
    """The vendor's text of the file ``path``, as kept."""
    return (KEPT / FILES[path]).read_text()


def last_written():
    return json.loads(WRITTEN.read_text()) if WRITTEN.exists() else {}


def is_vendors(path, written):
    """Whether the file ``path`` is the vendor's: not as apply left it (another version of its software, or put back by
    restore). Without a record of it, only a library the vendor built is known to be."""
    kept = FILES[path]
    if kept in written:
        return md5(path) != written[kept]
    return path == LIBRARY and md5(path) in BUILDS


def keep_vendors_files():
    KEPT.mkdir(parents=True, exist_ok=True)
    written = last_written()
    for path, kept in FILES.items():
        if is_vendors(path, written) or not (KEPT / kept).exists():
            (KEPT / kept).write_bytes(PRELOAD.sub(b"", path.read_bytes()) if path in STARTS else path.read_bytes())


def patch_library(build):
    call, routine, patched = BUILDS[build]
    data = patch(LIBRARY.read_bytes(), call, routine)
    if hashlib.md5(data).hexdigest() != patched:
        sys.exit("the patched library is not the expected one")
    replace(LIBRARY, data)


def configure(head):
    """The head on the configuration file ``head``, the wrists at their size, from the vendor's files each time: the
    head goes from either configuration to the other."""
    replace(CONFIG.parent / "per_camera_config" / HEAD_SDK, HEAD_SDK_CONFIG.encode())
    cameras = original(CONFIG).replace('"%s"' % HEAD_DEPTH, '"%s"' % head)
    replace(CONFIG, WRIST_DEPTH.sub("", cameras).encode())
    for path in (CONFIG.parent / name for name in WRIST_FILES):
        size = r"\g<1>[%d, %d]" % (WRIST_WIDTH, WRIST_HEIGHT)
        replace(path, re.sub(r"(color: *)\[\d+, *\d+\]", size, original(path)).encode())
    replace(CONFIG.parent / D405, re.sub(r"(Sharpness: *)[\d.]+", r"\g<1>0.0", original(CONFIG.parent / D405)).encode())
    for path in PARAMETERS:
        parameters = dict(json.loads(original(path)), wrist_width=WRIST_WIDTH, wrist_height=WRIST_HEIGHT)
        replace(path, json.dumps(parameters, indent=4).encode())


def load_keeper(uvckeep):
    """The start scripts load the head's stream keeper, or not."""
    if uvckeep:
        replace(UVCKEEP, UPLOADED.read_bytes())
    preload = "export LD_PRELOAD=%s\n" % UVCKEEP if uvckeep else ""
    for path in STARTS:
        replace(path, original(path).replace("\n", "\n" + preload, 1).encode())  # after its #! line


def apply(head, uvckeep=""):
    build = md5(LIBRARY)
    if build not in BUILDS and build not in PATCHED:
        sys.exit("the camera library %s is no build the patch knows: left alone" % build)
    keep_vendors_files()
    if build in BUILDS:
        patch_library(build)
    configure(head)
    load_keeper(uvckeep)
    WRITTEN.write_text(json.dumps({kept: md5(path) for path, kept in FILES.items()}))
    stop()  # last: whatever starts the driver next starts it on these files


def restore():
    stop_driver()
    written = last_written()
    for path, kept in FILES.items():
        # One the vendor has replaced since is newer than the kept one and stays; one it has no more is not made again.
        if path.exists() and (KEPT / kept).exists() and written.get(kept, md5(path)) == md5(path):
            replace(path, (KEPT / kept).read_bytes())
    (CONFIG.parent / "per_camera_config" / HEAD_SDK).unlink(missing_ok=True)
    UVCKEEP.unlink(missing_ok=True)


if __name__ == "__main__":
    {"apply": apply, "restore": restore}[sys.argv[1]](*sys.argv[2:])
END_OF_PROGRAM
}

start_vendor() {
  sudo -Hu "$SUDO_USER" sh -es "$@" <<'END_OF_PROGRAM'
#!/bin/sh
# start_vendor.sh accessory_monitor|cameras ORIN_ADDRESS ROBOT_ADDRESS: runs on the Orin as its account and starts that
# program of the vendor's with the environment its boot scripts give it: the accessory monitor again (one that runs is
# ended), or the camera driver, which must be stopped.
export ROS_MASTER_URI="http://$3:11311" ROS_IP="$2"
export ASTRIBOT_ROS=1 ASTRIBOT_ROS_INSTALL_PATH=/opt/ros/noetic ASTRIBOT_CAMERA_INFO_PATH=/etc/config/camera_info.json
export ASTRIBOT_CAMERA_INSTALL_PATH="$HOME/astribot_workspace/astribot_device_driver/astribot_camera_abs"
scripts=$HOME/astribot_workspace/astribot_scripts
case $1 in
  accessory_monitor)
    export ROS_HOSTNAME="$2"
    pkill -f '^python3 .*acc_system_monitor.py'
    cd "$scripts" || exit 0
    setsid bash -c 'source /opt/ros/noetic/setup.sh; exec python3 acc_system_monitor.py' \
      > /tmp/s1u-accessory-monitor.log 2>&1 < /dev/null &
    ;;
  cameras)
    setsid bash "$scripts/scripts/debug_scripts/debug_low_camera.sh" > /tmp/s1u-camera-start.log 2>&1 < /dev/null &
    ;;
esac
END_OF_PROGRAM
}

take_back_system() {
  sh -es "$@" <<'END_OF_PROGRAM'
#!/bin/sh
# take_back_system.sh RULE: runs on the Orin as root when RLark gives the robot back: the cameras' udev rule file RULE
# and RLark's lines of /etc/hosts.
rm -f "$1" && udevadm control --reload-rules && sed -i '/ # s1u-robot$/d' /etc/hosts
END_OF_PROGRAM
}

take_back() {
  sudo -Hu "$SUDO_USER" sh -es "$@" <<'END_OF_PROGRAM'
#!/bin/sh
# take_back.sh LAUNCHER [OPERATOR]: runs on the Orin as its account when RLark gives the robot back: the adb key, the
# line commented out of LAUNCHER (end_stopped.sh) and the x86's own login, after which nothing reaches the Orin as the
# account. With OPERATOR the Addon leaves for good: the list of payloads and people's keys, whose comments start with
# it.
rm -f ~/.android/adbkey_rlark
[ -z "${2:-}" ] || rm -f ~/rl/.rlark-payloads
[ ! -e ~/"$1" ] || sed -i 's/^#s1u-stopped# //' ~/"$1"
[ ! -e ~/.ssh/authorized_keys ] || sed -i -e '/ s1u-robot$/d' ${2:+-e "/$2/d"} ~/.ssh/authorized_keys
END_OF_PROGRAM
}

# Takes back what s1u-robot placed on the Orin: its payloads' services, the vendor's camera files (their driver is
# started again), the NTP names, the cameras' USB rule, the adb key, the x86's login, and the vendor's LED script starts
# again at the next boot. The payloads' files stay, stopped: a takeover starts the same version again without switching
# it (orin_payloads.py). The uplink stays: the robot's way to the site. So do people's keys, as on the x86.
# Run by RLark on the Orin, as root through the sudo of the robot's account.
home=$(getent passwd "$SUDO_USER" | cut -d: -f6)
if [ -e "$home/rl/.rlark-payloads" ]; then
  for name in $(cat "$home/rl/.rlark-payloads"); do
    [ ! -x "$home/rl/$name/install" ] || "$home/rl/$name/install" remove
  done
fi
if [ -e "$home/rl/camera-timestamps/libastribot_camera_lib.vendor.so" ]; then
  camera_timestamps restore
  start_vendor cameras 192.168.0.11 192.168.0.10
fi
take_back_system /etc/udev/rules.d/70-s1u-camera.rules
take_back Documents/system_setup.sh
