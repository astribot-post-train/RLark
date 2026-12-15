"""Runs on an S1U Orin as its account (orin.py sends it on ssh's standard input): each camera frame stamped with when it
was taken, and the head camera kept to its color stream.

The vendor's camera library (libastribot_camera_lib.so, no source) stamps a UVC frame with its receive time minus 50 ms
and drops the kernel's buffer time. The patch below, made against its decompiled V4l2UvcCamera::captureOnce, calls a
routine placed in the code segment's padding instead: the kernel's first-packet time on the wall clock, and for camera id
9 (the head's Femto Bolt, which holds a frame about 57 ms before sending it) 57 ms earlier. The head runs the vendor's
own color-only UVC configuration: nothing uses its depth, and the Orbbec SDK path it leaves adds latency.

    python3 - apply|restore ORIN_ADDRESS ROBOT_ADDRESS
"""
import hashlib
import os
import subprocess
import sys
import time
from pathlib import Path

DRIVER = Path.home() / "astribot_workspace/astribot_device_driver/astribot_camera_abs"
LIBRARY = DRIVER / "astribot_camera/lib/libastribot_camera_lib.so"
CONFIG = DRIVER / "astribot_camera/config/camera_config/camera_config.yaml"
SCRIPTS = Path.home() / "astribot_workspace/astribot_scripts/scripts/debug_scripts"
KEPT = Path.home() / "rl/camera-timestamps"  # the vendor's two files as they were
VENDOR, PATCHED = "48735b628473ba1200b183bbd16cea1a", "935c88b5fbfa5d2902a1b360e05b0c63"
HEAD_DEPTH, HEAD_COLOR = "head_depth_camera.yaml", "head_depth_camera_color.yaml"
# (offset, vendor bytes, patched bytes). The routine: ldr w10,[x0,#16] (the camera's id_); clock_gettime REALTIME and
# MONOTONIC; x1 = the frame's v4l2 time [sp,#0x70] + (REALTIME - MONOTONIC) in us; if w10 == 9: x1 -= 57000; ret.
PATCH = [
    (0x60, "2c", "a0"), (0x68, "2c", "a0"),  # the first PT_LOAD's file and memory size end after the routine
    (0x2836b0, "e12f40f9e0699892", "e0ab0294000080d2"),  # bl routine; mov x0, #0 (was: ldr x1,[sp,#88]; mov x0, #-50000)
    (0x32e630, "00" * 112, "0a1040b9e93b40f9ff8300d1200080d2e1030091280e80d2010000d4000080d2e1430091280e80d2010000d4"
                           "e20f40a9e41741a9ff830091840002cba50003cb064888d2e601a0f2847c069b067d80d2a50cc69a8400058b"
                           "2101048b5f2500716100005406d59bd2210006cbc0035fd6"),
]


def md5(path):
    return hashlib.md5(path.read_bytes()).hexdigest()


def replace(path, data):
    staged = path.with_name(path.name + ".rlark")
    staged.write_bytes(data)
    os.replace(staged, path)  # the running driver keeps the file it mapped


def restart(orin, robot):
    """The vendor's stop, then its start once the head is a UVC device: leaving the Orbbec SDK, the Bolt re-enumerates
    for up to a minute, and a driver started before that runs without the head."""
    subprocess.run(["bash", str(SCRIPTS / "debug_stop_camera.sh")], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    for _ in range(90):
        if HEAD_COLOR not in CONFIG.read_text() or list(Path("/dev/v4l/by-id").glob("*Femto_Bolt*")):
            break
        time.sleep(1)
    environment = dict(os.environ, ASTRIBOT_ROS="1", ASTRIBOT_ROS_INSTALL_PATH="/opt/ros/noetic", ROS_IP=orin,
                       ROS_MASTER_URI="http://%s:11311" % robot, ASTRIBOT_CAMERA_INFO_PATH="/etc/config/camera_info.json",
                       ASTRIBOT_CAMERA_INSTALL_PATH=str(DRIVER))
    with open("/tmp/s1u-camera-start.log", "w") as log:
        subprocess.Popen(["bash", str(SCRIPTS / "debug_low_camera.sh")], env=environment, stdin=subprocess.DEVNULL,
                         stdout=log, stderr=subprocess.STDOUT, start_new_session=True)


def apply():
    KEPT.mkdir(parents=True, exist_ok=True)
    if md5(LIBRARY) == VENDOR:
        data = bytearray(LIBRARY.read_bytes())
        for offset, before, after in PATCH:
            if data[offset:offset + len(before) // 2] != bytes.fromhex(before):
                sys.exit("the vendor library differs at %#x" % offset)
            data[offset:offset + len(after) // 2] = bytes.fromhex(after)
        if hashlib.md5(data).hexdigest() != PATCHED:
            sys.exit("the patched library is not the expected one")
        if not (KEPT / "libastribot_camera_lib.vendor.so").exists():
            (KEPT / "libastribot_camera_lib.vendor.so").write_bytes(LIBRARY.read_bytes())
        replace(LIBRARY, bytes(data))
    if md5(LIBRARY) != PATCHED:
        sys.exit("the camera library is neither the vendor's nor the patched one: left alone")
    if not (KEPT / "camera_config.vendor.yaml").exists():
        (KEPT / "camera_config.vendor.yaml").write_bytes(CONFIG.read_bytes())
    replace(CONFIG, CONFIG.read_text().replace('"%s"' % HEAD_DEPTH, '"%s"' % HEAD_COLOR).encode())


def restore():
    for kept, path in (("libastribot_camera_lib.vendor.so", LIBRARY), ("camera_config.vendor.yaml", CONFIG)):
        if (KEPT / kept).exists():
            replace(path, (KEPT / kept).read_bytes())


if __name__ == "__main__":
    {"apply": apply, "restore": restore}[sys.argv[1]]()
    restart(*sys.argv[2:4])
