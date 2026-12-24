"""Runs on the Orin as its account (orin_host.py sends it; Python 3.8): orin_facts.py UPLINK_UNIT CAMERA_RULE
ROBOT_ADDRESS reads what the Orin's system has and changes nothing. Prints one line of JSON, every fact a line of text,
empty where there is nothing to read."""
import glob
import hashlib
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import xmlrpc.client

UPLINK, CAMERA_RULE, ROBOT_ADDRESS = sys.argv[1:]
ROS_MASTER_PORT = 11311
CAMERA_SERVICE = "/astribot_system_monitor/camera_control_command"
OURS = " # s1u-robot"  # ends each line RLark placed in /etc/hosts
WORKSPACE = os.path.expanduser("~/astribot_workspace")
CAMERA = WORKSPACE + "/astribot_device_driver/astribot_camera_abs/astribot_camera"
CAMERA_START = WORKSPACE + "/astribot_scripts/scripts/debug_scripts/debug_low_camera.sh"
TIME_CHAIN_LOGS = os.path.expanduser("~/logs/systemd_log/watch_log_ptp_sync_time_orin_*.log")
NTP_STEP_LINES = slice(134, 215)  # of the vendor's orin_sync.sh: where it waits for an NTP answer
NTP_TOOLS = ("/usr/bin/ntpdate", "/usr/sbin/chronyd", "/usr/sbin/ntpdate")
ANSWER_SECONDS = 3

socket.setdefaulttimeout(ANSWER_SECONDS)


def read(path):
    try:
        return open(path, encoding="utf-8", errors="replace").read()
    except OSError:
        return ""


def said(*command):
    """What ``command`` prints; nothing where the Orin does not have it."""
    try:
        printed = subprocess.run(command, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL).stdout
    except OSError:
        return ""
    return printed.decode(errors="replace")


def digest(algorithm, path):
    try:
        return hashlib.new(algorithm, open(path, "rb").read()).hexdigest()
    except OSError:
        return ""


def listed(lines, length=None):
    """``lines`` on one, each cut to ``length`` bytes and closed by a bar."""
    return "".join(line.encode()[:length].decode(errors="replace") + "|" for line in lines)


def our_hosts():
    return [line for line in read("/etc/hosts").splitlines() if line.endswith(OURS)]


def host_keys():
    keys = [" ".join(read(path).split()[:2]) for path in glob.glob("/etc/ssh/ssh_host_*_key.pub")]
    return "".join(key + "," for key in sorted(keys))


def uplink_addresses():
    """Of every device a default route leaves by."""
    devices = sorted(set(re.findall(r"\bdev (\S+)", said("ip", "-4", "route", "show", "default"))))
    return "\n".join(line.split()[3].split("/")[0] for device in devices
                     for line in said("ip", "-4", "-o", "addr", "show", "dev", device).splitlines())


def time_chain_missing():
    return "\n".join(name for name in ("ptp4l", "phc2sys") if not said("pgrep", "-x", name))


def time_chain_running():
    running = [said("pgrep", "-a", name).splitlines()[:1] for name in ("ptp4l", "phc2sys")]
    return "\n".join(line.split(" ", 1)[1] for lines in running for line in lines)


def time_chain_log():
    logs = sorted(glob.glob(TIME_CHAIN_LOGS), key=os.path.getmtime)
    return listed(said("tail", "-n", "4", logs[-1]).splitlines(), 160) if logs else ""


def answers_ntp(name):
    """The length of ``name``'s answer to one NTP request, or none."""
    try:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as client:
            client.sendto(b"#" + bytes(47), (name, 123))
            return len(client.recv(64))
    except OSError:
        return "none"


def time_chain_ntp():
    """The step of the vendor's start script that waits for an NTP answer before it starts the time chain: the names it
    asks, the tools it has, its lines."""
    ours = our_hosts()
    found = ["hosts=%d" % len(ours), *filter(shutil.which, ("ntpdate", "chronyd"))]
    found += ["%s=%s" % (name, answers_ntp(name)) for name in (line.split(" ")[1] for line in ours)]
    tools = "".join(path + " " for path in NTP_TOOLS if os.path.exists(path))
    step = read(os.path.expanduser("~/start_script/orin_sync.sh")).splitlines()[NTP_STEP_LINES]
    return "%s |%s|%s" % (" ".join(found), tools, listed((line for line in step if not re.match(" *(#|$)", line)), 110))


def vendor_ros():
    try:
        socket.create_connection((ROBOT_ADDRESS, ROS_MASTER_PORT)).close()
        master = "master reached"
    except OSError:
        master = "master not reached"
    processes = said("pgrep", "-c", "-f", "roslaunch|rosmaster|_node|rosrun").strip()
    environment = [line for path in sorted(glob.glob(WORKSPACE + "/*.sh")) + [os.path.expanduser("~/.bashrc")]
                   for line in read(path).splitlines() if "ROS_MASTER_URI" in line]
    return "%s; %s ROS processes; ROS_MASTER_URI in the vendor env: %s" % (
        master, processes, "".join(line + " " for line in environment[:2]))


def camera_driver():
    """The commit of the vendor's camera driver."""
    commit = re.search(r'PROJECT_NAME: "astribot_camera_abs".*?PROJECT_GIT_HASH\S*\s+"?([^"\s]*)',
                       read(WORKSPACE + "/VERSION.yaml"), re.S)
    return commit[1] if commit else ""


def head_firmware():
    versions = said("grep", "-aoE", "Firmware version: [0-9.]+", os.path.expanduser("~/Log/OrbbecSDK.log.txt")).split()
    return versions[-1] if versions else ""


def camera_library():
    """The camera library's md5, the head's (camera id 9) configuration file, the left wrist's color size, WxH, and the
    md5 of the stream keeper the driver's start script loads (camera_timestamps.py)."""
    config = CAMERA + "/config/camera_config"
    head = re.findall(r'^ *- id: 9$.*?config_file: *"(.*?)"', read(config + "/camera_config.yaml"), re.M | re.S)
    wrist = read(config + "/per_camera_config/left_hand_camera_color.yaml")
    size = re.findall(r"^ *color: *\[(\d*), *(\d*)\]", wrist, re.M)
    keeper = re.findall(r"^export LD_PRELOAD=(.*)", read(CAMERA_START), re.M)
    found = [digest("md5", CAMERA + "/lib/libastribot_camera_lib.so"), *head, *map("x".join, size),
             *(digest("md5", path) for path in keeper)]
    return "\n".join(filter(None, found))


def accessory_monitor():
    """The vendor's accessory monitor (it serves the camera driver's start and stop): registered with the x86's master
    or not, its process's age and the Orin's uptime in seconds (-1: no process)."""
    try:
        master = xmlrpc.client.ServerProxy("http://%s:%d" % (ROBOT_ADDRESS, ROS_MASTER_PORT))
        registered = "registered" if master.lookupService("/rlark", CAMERA_SERVICE)[0] == 1 else "unregistered"
    except Exception:  # no master there, or something else answers
        registered = "unreached"
    process = said("pgrep", "-f", "^python3 .*acc_system_monitor.py").split()
    age = said("ps", "-o", "etimes=", "-p", process[0]).strip() if process else ""
    return "%s %s %s" % (registered, age or "-1", read("/proc/uptime").split(".")[0])


facts = dict(
    unit=digest("sha256", "/etc/systemd/system/" + UPLINK),
    active=said("systemctl", "is-active", UPLINK),
    forwarding=read("/proc/sys/net/ipv4/ip_forward"),
    addresses=uplink_addresses(),
    camera=read(CAMERA_RULE),
    ntp_hosts=listed(our_hosts()),
    host_keys=host_keys(),
    time_chain=time_chain_missing(),
    time_chain_log=time_chain_log(),
    time_chain_ntp=time_chain_ntp(),
    time_chain_running=time_chain_running(),
    camera_driver=camera_driver(),
    head_firmware=head_firmware(),
    vendor_ros=vendor_ros(),
    # nvpmodel -q also prints errors after the mode on some releases; its status file holds the mode alone.
    power_mode="\n".join(re.findall("^pmode:(.*)", read("/var/lib/nvpmodel/status"), re.M)),
    camera_library=camera_library(),
    accessory_monitor=accessory_monitor(),
)
print(json.dumps({name: text.rstrip("\n").replace("\n", " ") for name, text in facts.items()}))
