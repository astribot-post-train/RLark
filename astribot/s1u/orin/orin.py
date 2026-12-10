"""Each S1U robot's x86 keeps its own Orin (user 11-12/13: nobody logs into an Orin, nothing is done per machine): a
container of the node tuner's Pod (Addon s1u-robot), on every S1U robot x86. Every minute it logs into the robot's
Orin over the robot's internal network (S1U_ORIN_IP_ADDRESS, the same on every robot) and makes it what the Addon
declares:

- the x86's uplink through the Orin (s1u-orin-uplink.service: forwarding and masquerade for the x86's address, there
  from the Orin's boot), as this image has it; the Orin's uplink addresses written for the node profile's rules
  (none is the x86's, none is of the robot's own network). Units the Addon retires (orinRetiredUnits: the same
  uplink under an earlier name) are stopped and removed, and this one started again at once, since stopping such a
  unit deletes the forwarding rules both of them hold;
- the cameras' USB rule (the devices of the cameras' vendors the account's), and the cameras for this Pod's camera
  service (device/cameras.py) as the Orin's account, through the directory the two share (/camera). Each camera is
  found by its serial number in the Orin's /etc/config/camera_info.json (the vendor's record of which camera is
  which: name -> serial). Every minute, where each camera is on the USB (usb: {name: {path, device, speed, hubs}}).
  On request ({"id", "cameras": the vendor's names}), each id done once, also across a restart of this container, the
  result beside it: reset-request, when it restarted the vendor's camera driver and still had no frames, the cameras'
  USB devices reset (reset-result {"id", "ok", "detail", "reset", "missing", "failed", "finished_at"}: the names reset and
  those without a USB device, both left out when the reset did not run); diagnose-request, when it gave a camera up,
  what the Orin shows of each (diagnose-result {"id", "cameras": {name: diagnosis}, "finished_at"}): on the USB or
  not and where, whether the vendor's camera process runs, and for an Orbbec camera the SDK opens (usbfs) whether its
  log has the colour and depth streams (s1u-03 11-21: colour stopped, depth went on, no USB error);
- a vendor process that must not run there (the profile's S1U_ORIN_STOPPED) ended at every pass, and the line that
  starts it in the vendor's start script (S1U_ORIN_STOPPED_LAUNCHER) commented out;
- the site's adb key the headsets trust (the secret's adb_key, if it holds one) as ~/.android/adbkey_rlark;
- every VR_SECONDS, the VR headsets on the Orin's USB (Meta's vendor id, read from sysfs: a headset not yet allowed
  USB debugging is seen too) and what the adb server already running there says of each, asked over its socket
  (VR_PROBE: never starting a server, whose keys would then be only the account's own): its name, serial, USB state
  (device | unauthorized | offline | no_adb, no server answering), whether the Oculus browser is installed and its
  debugging socket open; and the adb keys the server holds, by the fingerprint the headset's prompt shows (MD5 of the
  key in adb's own format): the one it asks a headset to trust (its HOME's ~/.android/adbkey) and the extra ones
  (ADB_VENDOR_KEYS: the site's adb key). Published only as it changes: label rlark.io/vr-state, one word, none (no
  headset) | ready (a headset authorized with its browser installed) | unauthorized | no_browser | offline |
  no_adb, and annotation rlark.io/vr, the whole as JSON. A state only: no Run, power or self-check depends on it;
- the payloads the Addon declares (orinPayloads, "NAME=IMAGE,..."): each image's /payload directory, copied into
  this Pod by an init container, as ~/rl/NAME.<hash of its files> on the Orin with ~/rl/NAME a link to it (the hash
  is the version). A payload's own script ``install`` places what only root can (its units, its USB rules) and
  starts it: run through sudo as ``install`` after a new version is unpacked, ``install restart`` when the link is
  switched to it, ``install remove`` when the payload is no longer declared, and ``install status`` every pass once
  it runs the declared version: its service's health as key=value lines (active and sub, the unit's states; restarts,
  its automatic restarts; since and age, when it entered that state and the seconds since; one log= line for each of
  its last journal lines), on the Node with the payload's versions (lamp-bridge 11-26: a day of crash loop that the
  Node, saying ok, did not show). It finds the robot's addresses and the account in rlark.env beside it. A new version is switched to only when the node tuner says so
  (/run/rlark/s1u/rollout): a restart of a payload may end what it serves, so the tuner holds the robot's maintenance
  lease for it, taken while nobody uses the robot, in its wave and its place among the site's robots (node_tuner.py).
RLark depends on a payload's image reference only, never on what it is made of.

The login is one site-level set in the Addon's secret (orinAccessSecret), mounted in memory at /orin-access:
ssh_key (the x86's key to the Orin), password (the Orin account's, also sudo's) and, optionally, adb_key. A new Orin
does not have the key yet: the first login is by password (ssh's own SSH_ASKPASS, whose helper reads the mounted
file) and adds the key's public line to authorized_keys. The password is written to sudo's standard input and is in
no argument, environment variable, log or file of this container's making.

The Orin's ssh host key is trusted on first use and kept on this robot's Node (annotation s1u.rlark.io/orin-host-key,
written here, kept by the cluster across a reinstalled x86). Once it differs, nothing more is sent to that address,
the state says identity_changed with both fingerprints, and a person confirms the new one by setting the Node's
annotation s1u.rlark.io/orin-host-key-confirm to the presented fingerprint (through RLark: whoever may write the
robot's Node may confirm). The key RLark gave the Orin when the robot joined (a NodeClass with rotateHostKey; the
join writes its fingerprint to the Node's annotation rlark.io/entry-host-key before the Orin shows it) needs no person:
it is trusted as "rotated by RLark". Every trust is recorded: the annotation s1u.rlark.io/orin-host-key-trust and an
Event.

The state is on the Node: label s1u.rlark.io/orin-state, one word: ok | updating | no_access (the secret is not in the
cluster yet) | unreachable | login_failed | identity_changed | payload_down (a payload's service is not active, or
restarted itself within the last RESTARTED_SECONDS: the error names it) | time_chain_down (ptp4l or phc2sys does
not run there) | failed; with the Addon's profile=removed, removing (the
host is marked in use) | removed (remove: nothing of the Addon's is left there); annotation s1u.rlark.io/orin, the
whole state as JSON (reachable, identity, trust, fingerprints, serial, payloads, the last camera reset and diagnosis,
failures). The camera service tells the Node of each reset and diagnosis (Events CameraUsbReset, CameraStuck).

Standard library and the image's ssh only."""
import base64
import hashlib
import io
import json
import os
import ssl
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import urllib.request
from pathlib import Path

HERE = Path(__file__).resolve().parent
ACCESS = "/orin-access"
PAYLOADS = Path("/payloads")  # one directory per declared payload, filled by the init containers
IN_USE = Path("/in-use")  # the host's /run/rlark/in-use
# The trusted host key and serial as the Node last had them (public), on the robot's disk in a directory of root's:
# this container runs as root without any capability and writes only what root owns (11-14: the robot's data
# directory is the vendor account's, the write was refused and the pass ended there).
KEPT = "/state/orin_trust.json"
# The robot's cameras' USB vendors (Orbbec: head and torso; Intel: the wrists' RealSense), whose devices the account
# may reset; how often the camera service's request is looked for, and where (the Pod's shared directory).
CAMERA_VENDORS, WATCH_SECONDS, CAMERAS = ("2bc5", "8086"), 5, "/camera"
# Run on the Orin as its account with the vendor's names of the cameras to reset: each one's serial number from the
# vendor's /etc/config/camera_info.json (camera name -> serial), the USB device of that serial by its sysfs entry,
# reset through usbfs (USBDEVFS_RESET); prints "NAME bus BBB dev DDD" for each device reset.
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
# Run on the Orin as root (a hub is not the account's): the power of every hub port without a device taken away
# (ClearPortFeature PORT_POWER through usbfs), given back after REPOWER_SECONDS and the bus left that long to find
# what is there. A camera that fell off the bus under a hub that stayed (12-03: the head's of six robots, the torso's
# and the wrists' of two, some right after their USB reset; no reset reaches a device that is not there, and the
# vendor's 重启 does not take the hubs' power away) is found again once its port's power came back. A port's power is
# the USB 2 and the USB 3 hub's together, so one whose camera works keeps it. The ports given as arguments are those
# of cameras that are on the bus and take no reset (s1u-147 12-03: its head, No such device), whose power goes the
# same way. Prints "repowered <hub>.<port> ...".
REPOWER_SECONDS, FOUND_SECONDS = 3, 20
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
# Run on the Orin as its account (python3 -, the script on standard input): each camera of the vendor's
# /etc/config/camera_info.json on the USB by its serial (its sysfs entry: path, device number, speed, vendor, the hubs
# from the root port down, its first interface's driver), whether the vendor's camera process runs, and in the Orbbec
# SDK's log (None without one) the seconds since its last COLOR and DEPTH stream lines and the frame timeouts after the
# last COLOR one; every other device on the bus (a camera swapped without its record, one that came up as something else), the hubs there and the record's serials: what a camera not found is told by; one line of JSON. The log's lines begin "[MM/DD HH:MM:SS.ffffff]", without the year.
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
    if not known:
        continue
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
CAMERA_RULE = '/etc/udev/rules.d/70-s1u-camera.rules'
HOST = "/host"  # the host's /run/rlark/s1u, the node profile's state
ACCOUNT = "/var/run/secrets/kubernetes.io/serviceaccount"
HOST_KEY, TRUST, CONFIRM = ("s1u.rlark.io/orin-host-key", "s1u.rlark.io/orin-host-key-trust",
                            "s1u.rlark.io/orin-host-key-confirm")
# The fingerprint of the host key RLark gave the Orin when the robot joined (EntryHostKeyAnnotation of extensions/station).
ROTATED = "rlark.io/entry-host-key"
STATE, STATE_ALL, SERIAL = "s1u.rlark.io/orin-state", "s1u.rlark.io/orin", "s1u.rlark.io/orin-serial"
# People's keys (the job secret robot-ssh-keys the gateway keeps from RLark's SSH key page, mounted at SSH_KEYS), which
# log in to the Orin's account too; each line placed ends with a comment that starts with OPERATOR. What the Orin is
# known by, its host keys and its account's own keys, goes on the Node as SSH_KEYS_ANNOTATION.
SSH_KEYS, OPERATOR, SSH_KEYS_ANNOTATION = "/ssh-keys/authorized_keys", " rlark-operator:", "rlark.io/orin-ssh-keys"
PERIOD_SECONDS, LONGEST_SECONDS = 60, 900
# The VR headsets (Meta's USB vendor id) and the adb server's view of them, every VR_SECONDS, on the Node as VR_STATE
# (label) and VR (annotation).
VR_SECONDS, META_VENDOR, VR_STATE, VR = 10, "2833", "rlark.io/vr-state", "rlark.io/vr"
# Run on the Orin as its account (Python 3.8): JSON {adb: whether a server answered, primary: the public key it asks
# headsets to trust, extra: its ADB_VENDOR_KEYS paths, headsets: [{serial, name, usb, browser, devtools}]}. Only the
# running server's socket is asked (adb's own client would start a server without the site's key).
VR_PROBE = r"""import glob, json, os, socket
def ask(*requests):
    connection = socket.create_connection(("127.0.0.1", 5037), 3)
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
read = lambda path: open(path).read().strip() if os.path.exists(path) else ""
usb = {read(d + "/serial"): read(d + "/product") for d in glob.glob("/sys/bus/usb/devices/*")
       if read(d + "/idVendor") == "2833" and read(d + "/bDeviceClass") != "09" and read(d + "/serial")}
try:
    listed = ask("host:devices")
except OSError:
    listed = None
states = dict(line.split()[:2] for line in (listed or "")[4:].splitlines() if line.strip())
headsets = []
for serial in sorted(set(usb) | set(states)):
    state = states.get(serial, "no_adb" if listed is None else "absent")
    headset = dict(serial=serial, name=usb.get(serial, ""), usb=state, browser=None, devtools=None)
    if state == "device":
        shell = (ask("host:transport:" + serial, "shell:pm path com.oculus.browser >/dev/null && echo browser; "
                     "grep -q chrome_devtools_remote /proc/net/unix && echo devtools; getprop ro.product.model") or "").split()
        headset.update(browser="browser" in shell, devtools="devtools" in shell,
                       name=headset["name"] or " ".join(word for word in shell if word not in ("browser", "devtools")))
    headsets.append(headset)
server = next((pid for pid in os.listdir("/proc") if pid.isdigit() and "fork-server" in read("/proc/%s/cmdline" % pid)), None)
environment = dict(item.split("=", 1) for item in open("/proc/%s/environ" % server).read().split("\0") if "=" in item) if server else {}
home = environment.get("HOME", os.path.expanduser("~"))
print(json.dumps(dict(adb=listed is not None, primary=read(home + "/.android/adbkey.pub"),
                      extra=[path for path in environment.get("ADB_VENDOR_KEYS", "").split(":") if path], headsets=headsets)))
"""
# A payload's service that restarted itself this recently is down; of its journal, this many characters a line.
RESTARTED_SECONDS, LOG_CHARACTERS = 300, 200
UPLINK = "s1u-orin-uplink.service"


def api_server():
    """host:port of the API server as this robot's kubelet reaches it (the node tuner writes it): the cluster's
    service address answers only once kube-proxy runs again after kubelet started (a takeover), this one at once."""
    try:
        return open("/host/api-server").read().strip()
    except OSError:
        return "%s:%s" % (os.environ["KUBERNETES_SERVICE_HOST"], os.environ["KUBERNETES_SERVICE_PORT"])


def uplink_setup():
    """The shell script that places the x86's uplink on an Orin, made of the unit and nothing else: what each pass
    runs, and what RLark hands to a new robot's Orin when it first joins (the S1U NodeClass's uplink.setup, the Addon's
    bootstrap/orin-uplink.sh, which ``orin.py --uplink-setup`` prints). Run as root, any number of times."""
    unit = (HERE / UPLINK).read_text()
    return """#!/bin/sh
# s1u-orin-uplink %s: generated from extensions/s1u/orin/%s (orin.py --uplink-setup).
set -eu
unit=/etc/systemd/system/%s
new=$(mktemp)
cat > "$new" <<'S1U_ORIN_UPLINK'
%sS1U_ORIN_UPLINK
if ! cmp -s "$new" "$unit"; then
  install -m 644 "$new" "$unit"
  systemctl daemon-reload
  systemctl restart %s
fi
rm -f "$new"
systemctl enable --quiet %s
# Stopped, or forwarding switched off since: started again (its rules are added only where missing).
[ "$(systemctl is-active %s)" = active ] && [ "$(cat /proc/sys/net/ipv4/ip_forward)" = 1 ] \\
  || systemctl restart %s
""" % (hashlib.sha256(unit.encode()).hexdigest()[:16], UPLINK, UPLINK, unit, UPLINK, UPLINK, UPLINK, UPLINK)


def payload(directory, environment):
    """(version, tar.gz) of a payload directory with rlark.env, the robot's addresses for its install script. The
    version is the hash of the names and contents of the payload's own files."""
    files = {str(path.relative_to(directory)): path.read_bytes()
             for path in sorted(directory.rglob("*")) if path.is_file()}
    digest = hashlib.sha256()
    for name in sorted(files):
        digest.update(name.encode() + b"\0" + files[name] + b"\0")
    version = digest.hexdigest()[:16]
    files["rlark.env"] = "".join("%s=%s\n" % item for item in environment.items()).encode()
    files["VERSION"] = version.encode() + b"\n"
    archive = io.BytesIO()
    with tarfile.open(fileobj=archive, mode="w:gz") as tar:
        for name, content in files.items():
            member = tarfile.TarInfo(name)
            member.size = len(content)
            member.mode = 0o755 if name == "install" else 0o644
            tar.addfile(member, io.BytesIO(content))
    return version, archive.getvalue()


def delay(failures):
    """Seconds to the next attempt: every minute, doubling with each consecutive failure up to 15 minutes."""
    return min(PERIOD_SECONDS * 2 ** failures, LONGEST_SECONDS)


def verdict(known, presented):
    """What to do with the host key the Orin presents: trust it (the first seen), go on, or stop."""
    if known is None:
        return "first"
    return "trusted" if known == presented else "changed"


def in_use():
    """Why the host is in use now (each component's mark under /run/rlark/in-use: a Station that serves a Run, a
    session attached to the device layer), or ""."""
    marks = sorted(IN_USE.glob("*")) if IN_USE.is_dir() else []
    return "; ".join("%s: %s" % (path.name, path.read_text().strip()[:200]) for path in marks)


def adb_public_key(private_key):
    """The adb public key (its own format, android_pubkey_encode: words of n and R^2 mod n with -1/n mod 2^32, base64)
    of the RSA private key file ``private_key``, read through ssh-keygen; and its fingerprint as a headset's prompt
    shows it (MD5 of that key, colon-separated)."""
    blob = base64.b64decode(subprocess.run(["ssh-keygen", "-y", "-f", private_key], capture_output=True, text=True,
                                           check=True).stdout.split()[1])
    fields, at = [], 0
    while at < len(blob):
        size = int.from_bytes(blob[at:at + 4], "big")
        fields.append(blob[at + 4:at + 4 + size])
        at += 4 + size
    exponent, modulus = int.from_bytes(fields[1], "big"), int.from_bytes(fields[2], "big")
    words = (modulus.bit_length() + 31) // 32
    encoded = (words.to_bytes(4, "little") + ((-pow(modulus, -1, 1 << 32)) % (1 << 32)).to_bytes(4, "little")
               + modulus.to_bytes(words * 4, "little") + pow(2, words * 64, modulus).to_bytes(words * 4, "little")
               + exponent.to_bytes(4, "little"))
    return base64.b64encode(encoded).decode(), adb_fingerprint(base64.b64encode(encoded).decode())


def adb_fingerprint(public_key):
    """The fingerprint a headset's USB debugging prompt shows for the adb public key ``public_key`` (its first field)."""
    digest = hashlib.md5(base64.b64decode(public_key.split()[0])).hexdigest().upper()
    return ":".join(digest[at:at + 2] for at in range(0, len(digest), 2))


def vr_view(probe, site_key):
    """What the Node shows of the probe's answer: {state, headsets, keys}. keys: the adb server's, the one it asks a
    headset to trust (prompt) first; the site's key (``site_key``, (public, fingerprint) or None) stands for its path."""
    keys = [dict(role="prompt", public=probe["primary"].split()[0], fingerprint=adb_fingerprint(probe["primary"]))] if probe["primary"] else []
    for path in probe["extra"]:
        if path.endswith("adbkey_rlark") and site_key:
            keys.append(dict(role="site", public=site_key[0], fingerprint=site_key[1]))
    headsets = probe["headsets"]
    state = ("none" if not headsets else "ready" if any(item["usb"] == "device" and item["browser"] for item in headsets)
             else next(word for word, found in (
                 ("unauthorized", any(item["usb"] == "unauthorized" for item in headsets)),
                 ("no_browser", any(item["usb"] == "device" for item in headsets)),
                 ("no_adb", not probe["adb"]), ("offline", True)) if found))
    return dict(state=state, headsets=headsets, keys=keys)


class Orin:
    def __init__(self, address, user, robot_address, node, stopped, launcher, retired, ntp_names=()):
        self.address, self.user, self.node, self.stopped, self.launcher = address, user, node, stopped, launcher
        self.retired, self.robot_address = retired, robot_address
        # The Orin's /etc/hosts lines that send its NTP names to the x86 (node_profile.env S1U_ORIN_NTP_NAMES).
        self.ntp_hosts = "".join("%s %s # s1u-robot\n" % (robot_address, name) for name in ntp_names)
        environment = dict(S1U_ROS_IP_ADDRESS=robot_address, S1U_ORIN_IP_ADDRESS=address, S1U_ORIN_USER=user)
        self.payloads = {path.name: payload(path, environment)
                         for path in sorted(PAYLOADS.iterdir()) if path.is_dir()} if PAYLOADS.is_dir() else {}
        self.state = dict(reachable=False, identity=None, trust=None, failures=0,
                          payloads={name: dict(wanted=version) for name, (version, _) in self.payloads.items()})
        # The camera reset and diagnosis last done, as their results in the Pod's shared directory say: a request done
        # before this container restarted is not done again. The camera thread's own: each pass copies it to the state.
        self.camera = {action: json.loads(Path(CAMERAS + "/%s-result" % action).read_text())
                       for action in ("reset", "diagnose") if os.path.exists(CAMERAS + "/%s-result" % action)}
        self.wake = threading.Event()
        self.serial = None  # the Orin's hardware serial as the Node records it (known)
        self.kept = None  # the Node's record of the Orin as last written to KEPT
        self.confirm = None  # the fingerprint a person confirmed on the Node
        self.rotated = None  # the fingerprint of the key RLark gave the Orin, as the Node says
        self.directory = tempfile.mkdtemp(dir="/dev/shm")
        self.askpass = self.directory + "/askpass"
        Path(self.askpass).write_text("#!/bin/sh\nexec cat %s/password\n" % ACCESS)
        os.chmod(self.askpass, 0o700)

    # The cluster: this robot's Node holds the trusted host key and shows the state.
    def api(self, method, path, body=None, kind="application/merge-patch+json"):
        request = urllib.request.Request(
            "https://%s%s" % (api_server(), path),
            data=None if body is None else json.dumps(body).encode(), method=method,
            headers={"Authorization": "Bearer " + open(ACCOUNT + "/token").read(), "Content-Type": kind})
        context = ssl.create_default_context(cafile=ACCOUNT + "/ca.crt")
        with urllib.request.urlopen(request, context=context, timeout=10) as reply:
            return json.load(reply)

    def event(self, reason, message):
        at = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        self.api("POST", "/api/v1/namespaces/default/events", kind="application/json", body=dict(
            metadata=dict(generateName="s1u-orin-"), type="Normal", reason=reason, message=message,
            involvedObject=dict(kind="Node", name=self.node), source=dict(component="s1u-orin"),
            firstTimestamp=at, lastTimestamp=at, count=1))

    def known(self):
        """(the trusted host key, the record of its trust), each None before the first."""
        # The Node is the record. Its last reading stays on the robot's disk for the time the cluster is away: the
        # x86's uplink is this Orin, and it is then that the Orin must still be kept (11-13: 110 minutes without
        # the tunnel and nobody ended the LED script; s1u_02 cut off by its Orin and no pass reached the Orin).
        try:
            annotations = self.api("GET", "/api/v1/nodes/" + self.node)["metadata"].get("annotations", {})
        except OSError:
            if not os.path.exists(KEPT):
                raise
            kept = json.loads(Path(KEPT).read_text())
        else:
            self.confirm, self.rotated = annotations.get(CONFIRM), annotations.get(ROTATED)
            kept = dict(key=annotations.get(HOST_KEY), trust=json.loads(annotations.get(TRUST, "null")),
                        serial=annotations.get(SERIAL))
            if kept != self.kept:
                try:
                    Path(KEPT).write_text(json.dumps(kept))
                except OSError as error:  # the pass goes on with the Node's record; only a pass without the cluster needs the copy
                    print("The Orin's record is not kept on the robot (no pass while the cluster is away): %s" % error,
                          flush=True)
        self.kept, self.serial = kept, kept["serial"]
        return kept["key"], kept["trust"]

    def trust(self, key, fingerprint, how):
        """The Orin's host key from now on, with who trusted it and when on the Node and as an Event."""
        record = dict(fingerprint=fingerprint, at=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), how=how)
        self.api("PATCH", "/api/v1/nodes/" + self.node,
                 {"metadata": {"annotations": {HOST_KEY: key, TRUST: json.dumps(record), CONFIRM: None}}})
        # The robot's copy follows at once: a pass while the cluster is away must not hold the earlier key.
        self.kept = dict(key=key, trust=record, serial=self.serial)
        try:
            Path(KEPT).write_text(json.dumps(self.kept))
        except OSError as error:
            print("The Orin's record is not kept on the robot: %s" % error, flush=True)
        self.event("OrinHostKeyTrusted", "%s: the Orin's ssh host key %s trusted (%s)" % (self.node, fingerprint, how))
        print("Trusted the Orin's host key %s (%s)" % (fingerprint, how), flush=True)
        return record

    # The Orin.
    def scan(self):
        """(host key, fingerprint) the address presents now, or None."""
        line = subprocess.run(["ssh-keyscan", "-T", "5", "-t", "ed25519", self.address],
                              capture_output=True, text=True).stdout.strip()
        if not line:
            return None
        key = line.split(None, 1)[1]
        listing = subprocess.run(["ssh-keygen", "-lf", "-"], input=line, capture_output=True, text=True).stdout
        return key, listing.split()[1]

    def ssh(self, key, remote, data=b"", password=False):
        """``remote`` on the Orin, which must present ``key``; ``data`` to its standard input."""
        known = self.directory + "/known_hosts"
        # Replaced whole: the camera thread's ssh reads it while a pass writes it.
        staged = "%s.%d" % (known, threading.get_ident())
        Path(staged).write_text("%s %s\n" % (self.address, key))
        os.replace(staged, known)
        command = ["ssh", "-o", "UserKnownHostsFile=" + known, "-o", "StrictHostKeyChecking=yes",
                   "-o", "ConnectTimeout=5", "-o", "LogLevel=ERROR"]
        environment = dict(os.environ)
        if password:
            # Without a terminal ssh asks SSH_ASKPASS, which prints the mounted password to ssh's pipe.
            command += ["-o", "PreferredAuthentications=password", "-o", "PubkeyAuthentication=no",
                        "-o", "NumberOfPasswordPrompts=1"]
            environment.update(DISPLAY="none", SSH_ASKPASS=self.askpass)
        else:
            command += ["-i", ACCESS + "/ssh_key", "-o", "BatchMode=yes"]
        return subprocess.run(command + ["%s@%s" % (self.user, self.address), remote], input=data,
                              capture_output=True, timeout=180, env=environment, start_new_session=password)

    def sudo(self, key, remote):
        """``remote`` as root on the Orin, the password on sudo's standard input and nothing else there (-k: sudo
        asks for it every time, so it never reaches the command)."""
        return self.ssh(key, "sudo -k -S -p '' " + remote, Path(ACCESS + "/password").read_bytes().rstrip(b"\n") + b"\n")

    def upload(self, key, path, data):
        """``data`` as the account's file ``path`` on the Orin (what root then takes from there)."""
        return self.ssh(key, "umask 022; mkdir -p ~/rl && cat > %s" % path, data)

    def read(self, key, questions):
        """Each answer on the Orin under its name: one that prints nothing does not move the others up a line
        (s1u_01 11-14, first pass: the host route's address was read as the Orin's own, the sysctl file as a
        route)."""
        script = "; ".join("echo %s=$(%s)" % item for item in questions.items())
        # The vendor's files are Chinese, and a line cut to its length may end inside a character.
        return dict(line.split("=", 1) for line in self.ssh(key, script).stdout.decode(errors="replace").splitlines() if "=" in line)

    def reconcile(self):
        """One pass; the state's new fields, ``label`` among them."""
        if not os.path.exists(ACCESS + "/password"):
            # Without the login nothing was ever placed on an Orin whose host key was never trusted.
            if os.environ["S1U_NODE_WANTED"] == "removed" and self.known()[0] is None:
                return dict(label="removed", error=None, waiting=None)
            return dict(label="no_access", reachable=False, error="the Addon's orinAccessSecret is not in the cluster")
        scanned = self.scan()
        if scanned is None:
            return dict(label="unreachable", reachable=False, error="no ssh at %s" % self.address)
        key, fingerprint = scanned
        known, trust = self.known()
        identity = verdict(known, key)
        if identity == "changed" and fingerprint in (self.confirm, self.rotated):
            trust, identity = self.trust(key, fingerprint, "confirmed" if self.confirm == fingerprint else "rotated by RLark"), "trusted"
        if identity == "changed":
            # Nothing more goes to this address, the password least of all, until a person confirms.
            listing = subprocess.run(["ssh-keygen", "-lf", "-"], input="%s %s" % (self.address, known),
                                     capture_output=True, text=True).stdout
            return dict(label="identity_changed", reachable=True, identity="changed", trust=trust,
                        trusted_fingerprint=listing.split()[1], presented_fingerprint=fingerprint,
                        error="the Orin's ssh host key changed: confirm the new one (annotation %s)" % CONFIRM)
        if os.environ["S1U_NODE_WANTED"] == "removed":
            return self.remove(key if identity == "trusted" else None)
        if identity == "first":
            trust = self.trust(key, fingerprint, "first use")
        result = dict(reachable=True, identity="trusted", trust=trust, trusted_fingerprint=fingerprint,
                      presented_fingerprint=None)
        if self.ssh(key, "true").returncode:
            public = subprocess.run(["ssh-keygen", "-y", "-f", ACCESS + "/ssh_key"], capture_output=True,
                                    text=True, check=True).stdout.strip() + " s1u-robot"
            login = self.ssh(key, 'umask 077; mkdir -p ~/.ssh; line=$(cat); grep -qxF "$line" ~/.ssh/authorized_keys '
                                  '2>/dev/null || echo "$line" >> ~/.ssh/authorized_keys', public.encode(), True)
            if login.returncode:
                return dict(result, label="login_failed", error=login.stderr.decode(errors="replace")[-300:])
            print("First login to the Orin by password: the site's ssh key is authorized there now", flush=True)
        # Which Orin this is: its hardware serial (the ssh host key is the vendor image's, the same on every Orin).
        serial = self.ssh(key, "tr -d '\\0' < /proc/device-tree/serial-number").stdout.decode().strip()
        if serial and serial != self.serial:
            if self.serial:
                self.event("OrinReplaced", "%s: another Orin answers (%s, was %s)" % (self.node, serial, self.serial))
            self.api("PATCH", "/api/v1/nodes/" + self.node, {"metadata": {"annotations": {SERIAL: serial}}})
            self.serial = serial
        result["serial"] = serial
        # The vendor process that must not run there (node_profile.env S1U_ORIN_STOPPED): its line in the vendor's
        # start script is commented out, so that an Orin booting without the cluster does not start it either (s1u_01
        # 11-13: 110 minutes without the tunnel left 617 registrations on the ROS master), and it is ended where it runs.
        ended = self.ssh(key, "sed -i -E '\\#%s# s/^[^#]/#s1u-stopped# &/' ~/%s; pkill -e -f -- '%s' || true"
                         % (self.stopped, self.launcher, self.stopped)).stdout.decode().strip()
        if ended:
            print("Ended on the Orin: %s" % ended.replace("\n", "; "), flush=True)
        steps = self.root(key, result)
        if os.path.exists(ACCESS + "/adb_key"):
            held = self.read(key, dict(adb_key="sha256sum ~/.android/adbkey_rlark 2>/dev/null | cut -c1-64"))
            if hashlib.sha256(Path(ACCESS + "/adb_key").read_bytes()).hexdigest() != held["adb_key"]:
                steps.append(self.ssh(key, "umask 077; mkdir -p ~/.android; cat > ~/.android/adbkey_rlark",
                                      Path(ACCESS + "/adb_key").read_bytes()))
        steps += self.operator_keys(key, result)
        waiting = self.place(key, steps, result)
        failed = next((step for step in steps if step.returncode), None)
        if failed:
            return dict(result, label="failed", error=failed.stderr.decode(errors="replace")[-300:])
        down = ["%s: %s (%s), %d automatic restarts, %d s in this state" % (
                    name, health["active"], health["sub"], health["restarts"], health["age"])
                for name, health in ((name, versions.get("health")) for name, versions in result["payloads"].items())
                if health and (health["active"] != "active" or health["restarts"] and health["age"] < RESTARTED_SECONDS)]
        if down:
            return dict(result, label="payload_down", error="; ".join(down), waiting=waiting or None)
        if result.get("time_chain_down"):
            return dict(result, label="time_chain_down", error="%s does not run on the Orin: its clock does not follow "
                        "the x86 (the vendor's monitor reports 12260000); its start script's log: %s" % (
                            result["time_chain_down"], result["time_chain_log"] or "none"), waiting=waiting or None)
        return dict(result, label="updating" if waiting else "ok", error=None, waiting=waiting or None)

    def operator_keys(self, key, result):
        """People's keys as the account's (the steps taken), and the Orin's own keys in ``result``."""
        wanted = sorted(line for line in Path(SSH_KEYS).read_text().splitlines() if line.strip()) if os.path.exists(SSH_KEYS) else []
        read = self.read(key, dict(placed="grep '%s' ~/.ssh/authorized_keys 2>/dev/null | tr '\\n' ','" % OPERATOR,
                                   host="cut -d' ' -f1,2 /etc/ssh/ssh_host_*_key.pub | tr '\\n' ','",
                                   clients="cut -d' ' -f1,2 ~/.ssh/id_*.pub 2>/dev/null | tr '\\n' ','"))
        lines = {name: sorted(line for line in read.get(name, "").split(",") if line) for name in ("placed", "host", "clients")}
        result["ssh_keys"] = dict(account=self.user, address=self.address, host=lines["host"], clients=lines["clients"])
        if lines["placed"] == wanted:
            return []
        print("People's ssh keys on the Orin: %d" % len(wanted), flush=True)
        return [self.ssh(key, "umask 077; mkdir -p ~/.ssh; touch ~/.ssh/authorized_keys; { grep -v '%s' ~/.ssh/authorized_keys; "
                              "cat; } > ~/.ssh/authorized_keys.rlark && mv ~/.ssh/authorized_keys.rlark ~/.ssh/authorized_keys"
                         % OPERATOR, "".join(line + "\n" for line in wanted).encode())]

    def root(self, key, result):
        """What only root places: the x86's uplink, the units the Addon retires, the cameras' USB rule. The steps
        taken."""
        read = self.read(key, dict(
            unit="sha256sum /etc/systemd/system/%s 2>/dev/null | cut -c1-64" % UPLINK,
            active="systemctl is-active %s" % UPLINK,
            forwarding="cat /proc/sys/net/ipv4/ip_forward",
            addresses="for device in $(ip -4 route show default | grep -o 'dev [^ ]*' | cut -d' ' -f2 | sort -u); do "
                      "ip -4 -o addr show dev $device | awk '{print $4}' | cut -d/ -f1; done",
            retired="for unit in %s; do [ ! -e /etc/systemd/system/$unit.service ] || echo $unit; done" % " ".join(self.retired),
            camera="cat %s 2>/dev/null" % CAMERA_RULE,
            ntp_hosts="grep ' # s1u-robot$' /etc/hosts | tr '\\n' '|'",
            # Not this Addon's and left alone (a colleague's forwarding script of 10-28, root's): said, for a person.
            found="ls ~/orin_gateway.sh /run/orin-fleet-gateway-* 2>/dev/null",
            # The Orin's ssh host keys of every kind, read over the login its trusted key vouches for: what the
            # vendor's own programs on the x86 must know it by (node_profile.sh keeps their record).
            host_keys="cut -d' ' -f1,2 /etc/ssh/ssh_host_*_key.pub | sort | tr '\\n' ','",
            # The vendor's time chain on the Orin (ptp4l follows the x86, phc2sys the system clock): what its PTP
            # monitor on the x86 looks for every 30 s and reports as 12260000 when it is gone.
            time_chain="for name in ptp4l phc2sys; do pgrep -x $name > /dev/null || echo $name; done",
            # Why: the last lines of the log of the vendor's start script on the Orin (orin_sync.sh, which its
            # monitor on the x86 runs again and again).
            time_chain_log="tail -n 4 \"$(ls -t ~/logs/systemd_log/watch_log_ptp_sync_time_orin_*.log 2>/dev/null "
                           "| head -1)\" 2>/dev/null | cut -c1-160 | tr '\\n' '|'",
            # The time it waits for first: the commands and servers of its NTP step, and whether the Orin reaches them.
            time_chain_ntp="grep -c ' # s1u-robot$' /etc/hosts | sed 's/^/hosts=/'; for tool in ntpdate chronyd; do "
                           "command -v $tool > /dev/null && printf ' %s' $tool; done; for name in $(grep ' # s1u-robot$' "
                           "/etc/hosts | cut -d' ' -f2); do printf ' %s=' $name; python3 -c \"import socket, sys; "
                           "c = socket.socket(2, 2); c.settimeout(3); c.sendto(b'#' + bytes(47), (sys.argv[1], 123)); "
                           "print(len(c.recv(64)), end='')\" $name 2>/dev/null || printf none; done; printf ' |'; "
                           "ls /usr/sbin/chronyd /usr/sbin/ntpdate /usr/bin/ntpdate 2>/dev/null | tr '\\n' ' '; printf '|'; "
                           "sed -n '135,215p' ~/start_script/orin_sync.sh | grep -v '^ *#' | grep -v '^ *$' | cut -c1-110 | tr '\\n' '|'",
            # How the vendor's time chain runs on an Orin where it does (for one where it does not).
            time_chain_running="pgrep -a ptp4l | cut -d' ' -f2- | head -1; pgrep -a phc2sys | cut -d' ' -f2- | head -1",
            # The cameras' driver as the vendor's record on the Orin says (its commit), and the head camera's firmware
            # as the Orbbec SDK that opens it last logged it.
            camera_driver="awk '/PROJECT_NAME: \"astribot_camera_abs\"/ {f = 1} f && /PROJECT_GIT_HASH/ {gsub(/\"/, \"\", $2); "
                          "print $2; exit}' ~/astribot_workspace/VERSION.yaml 2>/dev/null",
            head_firmware="grep -aoE 'Firmware version: [0-9.]+' ~/Log/OrbbecSDK.log.txt 2>/dev/null | tail -1 | cut -d' ' -f3",
            # Whether the vendor's nodes on the Orin can be on the robot's ROS master (s1u-012 12-03: none of them
            # was, through two reboots): the master reached, the ROS processes running, the master they are told of.
            vendor_ros="timeout 3 bash -c 'echo > /dev/tcp/%s/11311' 2>/dev/null && printf 'master reached' || printf "
                       "'master not reached'; printf '; %%s ROS processes' $(pgrep -c -f 'roslaunch|rosmaster|_node|rosrun'); "
                       "printf '; ROS_MASTER_URI in the vendor env: '; grep -h ROS_MASTER_URI ~/astribot_workspace/*.sh "
                       "~/.bashrc 2>/dev/null | head -2 | tr '\\n' ' '" % self.robot_address))
        result["vendor_ros"] = read.get("vendor_ros", "")
        result["versions"] = dict(camera_driver=read.get("camera_driver", ""), head_firmware=read.get("head_firmware", ""))
        result["time_chain_running"] = read.get("time_chain_running", "")
        result["time_chain_down"] = read.get("time_chain", "")
        result["time_chain_log"] = ("%s; NTP step: %s" % (read.get("time_chain_log", ""), read.get("time_chain_ntp", ""))
                                    if result["time_chain_down"] else "")
        if read.get("host_keys", "").strip(","):  # none read is no keys, not an empty record of them
            Path(HOST + "/orin_host_keys").write_text(read["host_keys"].strip(",").replace(",", "\n") + "\n")
        if read["found"] != self.state.get("found"):
            print("On the Orin, not this Addon's and left alone: %s" % (read["found"] or "nothing"), flush=True)
        result["found"] = read["found"]
        Path(HOST + "/orin_addresses").write_text(read["addresses"] + "\n")
        result["uplink_addresses"] = read["addresses"].split()
        steps = []
        if result["time_chain_down"] and not in_use():
            # Started as the vendor's script starts them (Steps 2 and 3, after its NTP step, which it may never get
            # past: its monitor on the x86 starts it again every 30 s), on the interface towards the x86. Only while
            # nothing uses the robot: phc2sys steps the Orin's clock.
            device = "$(ip route get %s | grep -o 'dev [^ ]*' | cut -d' ' -f2)" % self.robot_address
            commands = dict(ptp4l="ptp4l -i %s -s -m -H --tx_timestamp_timeout 100" % device,
                            phc2sys="phc2sys -s %s -c CLOCK_REALTIME -w -m -S 1.0" % device)
            for name in result["time_chain_down"].split():
                steps.append(self.sudo(key, "sh -c \"setsid nohup %s > /tmp/s1u-%s.log 2>&1 < /dev/null &\"" % (commands[name], name)))
            print("The Orin's time chain started: %s" % result["time_chain_down"], flush=True)
        placed = (read["unit"] == hashlib.sha256((HERE / UPLINK).read_bytes()).hexdigest()
                  and read["active"] == "active" and read["forwarding"] == "1")
        if not placed or read["retired"]:
            # A retired unit's stop deletes the forwarding rules this one holds too: this one starts again at once.
            retire = "".join("systemctl disable --now --quiet %s.service; rm -f /etc/systemd/system/%s.service; " % (unit, unit)
                             for unit in read["retired"].split())
            steps.append(self.upload(key, "~/rl/.s1u-orin-uplink.sh", uplink_setup().encode()))
            # The setup script starts the unit when it changed or does not run; a restart beyond that would run its
            # stop step and drop the x86's forwarding for a moment. Only after a retired unit's stop, which deleted
            # the rules both hold, is it started again.
            again = " && systemctl restart %s" % UPLINK if read["retired"] else ""
            steps.append(self.sudo(key, "sh -c '%ssh ~%s/rl/.s1u-orin-uplink.sh%s'" % (retire, self.user, again)))
            print("The x86's uplink placed and started on the Orin%s" % (
                " (retired: %s)" % read["retired"] if read["retired"] else ""), flush=True)
        if read.get("ntp_hosts", "") != self.ntp_hosts.replace("\n", "|"):
            # Ours replaced whole, the vendor's lines left as they are.
            steps.append(self.upload(key, "~/rl/.s1u-ntp-hosts", self.ntp_hosts.encode()))
            steps.append(self.sudo(key, "sh -c \"sed -i '/ # s1u-robot$/d' /etc/hosts && cat ~%s/rl/.s1u-ntp-hosts >> "
                                        "/etc/hosts\"" % self.user))
        uid = self.ssh(key, "id -u").stdout.decode().strip()
        rules = ['SUBSYSTEM=="usb", ATTR{idVendor}=="%s", OWNER="%s", MODE="0660"' % (vendor, uid) for vendor in CAMERA_VENDORS]
        if read["camera"] != " ".join(rules):  # as read: the file's lines on one
            steps.append(self.upload(key, "~/rl/.s1u-camera.rules", "".join(rule + "\n" for rule in rules).encode()))
            # Taken out again when udev did not take it: the next pass sees no rule and tries again.
            steps.append(self.sudo(key, "sh -c 'install -m 644 ~%s/rl/.s1u-camera.rules %s && udevadm control --reload-rules%s "
                                        "|| { rm -f %s; exit 1; }'" % (self.user, CAMERA_RULE, "".join(
                                            " && udevadm trigger --subsystem-match=usb --attr-match=idVendor=%s" % vendor
                                            for vendor in CAMERA_VENDORS), CAMERA_RULE)))
        return steps

    def place(self, key, steps, result):
        """The declared payloads at their versions, those no longer declared removed. What waits, or ""."""
        held = Path(HOST + "/rollout")
        held = "" if held.exists() and held.read_text().startswith("allowed") else "the robot's maintenance"
        on = self.read(key, dict(declared="cat ~/rl/.rlark-payloads 2>/dev/null | xargs", **{
            name: "cat ~/rl/%s/VERSION 2>/dev/null" % name for name in self.payloads}))
        states, waiting = {}, []
        for name, (version, archive) in self.payloads.items():
            running = on[name] or "none"
            directory = "~/rl/%s.%s" % (name, version)
            if running != version:
                steps.append(self.ssh(key, "rm -rf {0} && mkdir -p {0} && tar -xz -C {0}".format(directory), archive))
                steps.append(self.sudo(key, "%s/install" % directory))
                if held:
                    waiting.append("%s %s is on the Orin; it starts with %s" % (name, version, held))
                    states[name] = dict(wanted=version, running=running)
                    continue
                # A directory there before the versions is kept aside; older versions go.
                steps.append(self.ssh(key, (
                    "cd ~/rl && {{ [ -L {1} ] || [ ! -e {1} ] || mv {1} {1}.before_{0}; }} && ln -sfn {1}.{0} {1} "
                    "&& ls -d {1}.* | grep -v -e '{0}$' -e before_ | xargs -r rm -rf").format(version, name)))
                steps.append(self.sudo(key, "%s/install restart" % directory))
                print("Payload %s %s started on the Orin (was %s)" % (name, version, running), flush=True)
            states[name] = dict(wanted=version, running=version)
        for name in set(on["declared"].split()) - set(self.payloads):
            steps += self.drop(key, name)
            print("Payload %s removed from the Orin: no longer declared" % name, flush=True)
        steps.append(self.ssh(key, "mkdir -p ~/rl && echo %s > ~/rl/.rlark-payloads" % " ".join(sorted(self.payloads))))
        # Each payload on its declared version says how its service is, all in one login. One whose service is not
        # there (the robot's return stopped it and kept its files) is started again: the same version, so no switch
        # and no maintenance; a service that fails is systemd's to restart.
        current = sorted(name for name, versions in states.items() if versions["running"] == versions["wanted"])
        if current:
            steps.append(self.sudo(key, "sh -c 'for name in %s; do i=~%s/rl/$name/install; ! $i status | grep -qx active=inactive "
                                        "|| { $i && $i restart; }; echo payload=$name; $i status; done'"
                                   % (" ".join(current), self.user)))
            for line in steps[-1].stdout.decode(errors="replace").splitlines():
                field, _, value = line.partition("=")
                if field == "payload":
                    states[value]["health"] = health = dict(log=[])
                elif field == "log":
                    health["log"].append(value[:LOG_CHARACTERS])
                else:
                    health[field] = int(value) if field in ("restarts", "age") else value
        result["payloads"] = states
        return "; ".join(waiting)

    def drop(self, key, name):
        """The steps that take a payload off the Orin: its own removal, then its files."""
        return [self.sudo(key, "sh -c '[ ! -x ~%s/rl/%s/install ] || ~%s/rl/%s/install remove'" % (
                    self.user, name, self.user, name)),
                self.ssh(key, "cd ~/rl && rm -rf {0} {0}.????????????????".format(name))]

    def remove(self, key):
        """Takes back what reconcile placed on the Orin, the x86's login last; ``key`` is the trusted host key, None
        where this Orin was never trusted (nothing of the Addon's went there). The uplink stays: it is the robot's way
        to the site, there since the robot joined, and the x86 that asks for the removal would cut itself off."""
        if key is None or self.ssh(key, "true").returncode:
            return dict(label="removed", error=None, waiting=None)
        busy = in_use()
        if busy:
            return dict(label="removing", error=None, waiting="the payloads stop when nothing marks the host in use (%s)" % busy)
        declared = self.read(key, dict(declared="cat ~/rl/.rlark-payloads 2>/dev/null | xargs"))["declared"].split()
        steps = [step for name in declared for step in self.drop(key, name)]
        steps += [self.sudo(key, "sh -c \"rm -f %s && udevadm control --reload-rules && sed -i '/ # s1u-robot$/d' "
                                 "/etc/hosts\"" % CAMERA_RULE), self.ssh(key, (
            "rm -f ~/rl/.rlark-payloads ~/.android/adbkey_rlark; sed -i 's/^#s1u-stopped# //' ~/%s; "
            "sed -i -e '/ s1u-robot$/d' -e '/%s/d' ~/.ssh/authorized_keys" % (self.launcher, OPERATOR)))]
        failed = next((step for step in steps if step.returncode), None)
        if failed:
            return dict(label="failed", error=failed.stderr.decode(errors="replace")[-300:])
        self.api("PATCH", "/api/v1/nodes/" + self.node, {"metadata": {"annotations": {HOST_KEY: None, TRUST: None, SERIAL: None}}})
        Path(KEPT).unlink(missing_ok=True)
        print("Removed from the Orin: the payloads, the cameras' USB rule, the adb key, people's keys and this x86's login", flush=True)
        return dict(label="removed", error=None, waiting=None)

    def follow(self):
        while True:
            try:
                result = self.reconcile()
            except Exception as error:  # the API server or ssh itself: reported like any other failure
                result = dict(label="failed", error="%s: %s" % (type(error).__name__, error))
            before = self.state.get("label")
            # A host key that changed waits for a person, not for a retry: its confirmation is read every minute; a
            # payload's service that is down is read again every minute too.
            good = result["label"] in ("ok", "updating", "payload_down", "time_chain_down", "removing", "removed", "identity_changed")
            self.state = dict(self.state, **result, failures=0 if good else self.state["failures"] + 1, since=(
                self.state.get("since") if before == result["label"] else time.time()), checked_at=time.time(),
                **{"camera_" + action: done for action, done in self.camera.items()})
            if before != result["label"]:  # one line per change, none while an Orin stays off
                print("Orin: %s%s" % (result["label"], ": %s" % result["error"] if result.get("error") else ""),
                      flush=True)
            ssh_keys = self.state.pop("ssh_keys", None)
            try:
                self.api("PATCH", "/api/v1/nodes/" + self.node, {"metadata": {
                    "labels": {STATE: result["label"]}, "annotations": {STATE_ALL: json.dumps(self.state), **(
                        {SSH_KEYS_ANNOTATION: json.dumps(ssh_keys)} if ssh_keys else {})}}})
            except OSError:
                pass  # written at the next pass
            self.wake.wait(delay(self.state["failures"]))
            self.wake.clear()

    def watch_vr(self):
        """Every VR_SECONDS, the VR headsets on the Orin (VR_PROBE) on the Node as they change."""
        site_key = adb_public_key(ACCESS + "/adb_key") if os.path.exists(ACCESS + "/adb_key") else None
        shown = None
        while True:
            try:
                known, _ = self.known()
                answer = known and self.ssh(known, "python3 -c '%s'" % VR_PROBE)
                if answer and not answer.returncode:
                    view = vr_view(json.loads(answer.stdout), site_key)
                    if view != shown:
                        self.api("PATCH", "/api/v1/nodes/" + self.node, {"metadata": {
                            "labels": {VR_STATE: view["state"]}, "annotations": {VR: json.dumps(view)}}})
                        if (shown or {}).get("state") != view["state"]:
                            print("VR: %s %s" % (view["state"], ", ".join("%s %s %s" % (item["name"], item["serial"], item["usb"])
                                                                         for item in view["headsets"])), flush=True)
                        shown = view
            except Exception as error:  # the Orin or the cluster away: looked at again
                print("VR on the Orin: %s: %s" % (type(error).__name__, error), flush=True)
            time.sleep(VR_SECONDS)

    def watch_cameras(self):
        """The camera service's requests, and every minute where the cameras are on the USB."""
        located = -PERIOD_SECONDS
        while True:
            time.sleep(WATCH_SECONDS)
            try:
                self.camera_pass()
                if time.monotonic() - located >= PERIOD_SECONDS:
                    located = time.monotonic()
                    self.camera_facts()
            except Exception as error:  # the Orin or the cluster away: looked at again
                print("Cameras on the Orin: %s: %s" % (type(error).__name__, error), flush=True)

    def camera_pass(self):
        """One look at the camera service's requests, each done once whatever comes of it, its result beside it."""
        for action, do in (("reset", self.reset_cameras), ("diagnose", self.diagnose_cameras)):
            try:
                request = json.loads(Path(CAMERAS + "/%s-request" % action).read_text())
            except (OSError, ValueError):  # none, or being written
                continue
            if request["id"] == self.camera.get(action, {}).get("id"):
                continue
            try:
                done = do(request["cameras"])
            except Exception as error:  # ssh timed out (a reset hung on a wedged device), the cluster away
                failed = "%s: %s" % (type(error).__name__, error)
                done = dict(ok=False, detail=failed) if action == "reset" else dict(
                    cameras=dict.fromkeys(request["cameras"], "Orin 没有回答（%s）" % failed))
            done = self.camera[action] = dict(done, id=request["id"], finished_at=time.time())
            Path(CAMERAS + "/%s-result.new" % action).write_text(json.dumps(done, ensure_ascii=False) + "\n")
            os.replace(CAMERAS + "/%s-result.new" % action, CAMERAS + "/%s-result" % action)
            print("Camera %s on the Orin (%s): %s" % (action, ", ".join(request["cameras"]), done.get("detail") or done["cameras"]), flush=True)

    def reset_cameras(self, names):
        """{ok: every one done, detail: one line, reset: the names reset, missing: the names without a USB device,
        failed: {name: why} of those whose reset the kernel refused (s1u-014 12-03: No such device, for 8 h)}:
        the USB devices of the cameras ``names`` reset through usbfs as the Orin's account, whose they are by the
        cameras' USB rule; no sudo. For one that is not on the bus, the hubs' empty ports get their power anew
        (USB_REPOWER, as root), and a camera found after that counts as reset. Without reset and missing when the reset did not run."""
        known, _ = self.known()
        if known is None:
            return dict(ok=False, detail="the Orin's host key is not trusted yet")
        done = self.ssh(known, "python3 -c '%s' %s" % (USB_RESET, " ".join(names)))
        if done.returncode:
            return dict(ok=False, detail=done.stderr.decode(errors="replace").strip().splitlines()[-1][-200:])
        lines = done.stdout.decode().splitlines()
        failed = {line.split(" ")[0]: line.split(" failed ", 1)[1] for line in lines if " failed " in line}
        devices = [line for line in lines if " failed " not in line]
        reset = [name for name in names if any(line.startswith(name + " ") for line in devices)]
        missing, repowered = [name for name in names if name not in reset and name not in failed], []
        if missing or failed:
            # Not on the bus, or there and taking no reset: its port's power taken away and given back, which a
            # camera found again (one that was there: as another device) was reset by.
            before = (self.camera_facts() or {}).get("cameras", {})
            wedged = {name: before[name] for name in failed if name in before}
            self.upload(known, "~/rl/.s1u-usb-repower.py", USB_REPOWER.encode())
            said = self.sudo(known, "python3 ~%s/rl/.s1u-usb-repower.py %s" % (
                self.user, " ".join(camera["path"] for camera in wedged.values())))
            back, until = [], time.monotonic() + FOUND_SECONDS  # a camera takes seconds to be on the bus again
            while len(back) < len(missing) + len(wedged) and time.monotonic() < until:
                time.sleep(3)
                found = (self.camera_facts() or {}).get("cameras", {})
                back = [name for name in missing if name in found] + [
                    name for name, camera in wedged.items() if name in found and found[name]["device"] != camera["device"]]
            repowered = ["%s; back on the bus: %s" % (
                said.stdout.decode().strip().replace("\n", ", ")[-300:] or "ports not repowered", ", ".join(back) or "none")]
            reset, missing = reset + back, [name for name in missing if name not in back]
            failed = {name: why for name, why in failed.items() if name not in back}
        return dict(ok=not missing and not failed, reset=reset, missing=missing, failed=failed, detail="; ".join(
            (["reset ok " + ", ".join(devices)] if devices else []) + repowered + (["no USB device of " + ", ".join(missing)] if missing else [])
            + ["%s: %s" % item for item in failed.items()]))

    def camera_facts(self):
        """The cameras' facts on the Orin (CAMERA_FACTS), each one's place on the USB written for the camera service;
        None when the Orin does not answer."""
        if not self.kept or not self.kept["key"]:
            return None
        done = self.ssh(self.kept["key"], "python3 -", CAMERA_FACTS.encode())
        if done.returncode:
            return None
        facts = json.loads(done.stdout)
        Path(CAMERAS + "/usb.new").write_text(json.dumps({name: {key: camera[key] for key in ("path", "device", "speed", "hubs", "product", "release")}
                                                          for name, camera in facts["cameras"].items()}) + "\n")
        os.replace(CAMERAS + "/usb.new", CAMERAS + "/usb")
        return facts

    def diagnose_cameras(self, names):
        """{cameras: {name: what the Orin shows of it, in a line}}."""
        facts = self.camera_facts()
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


def main():
    if "--uplink-setup" in sys.argv:
        print(uplink_setup(), end="")
        return
    lines = (line.split("=", 1) for line in open(os.environ["S1U_NODE_PROFILE"]).read().splitlines()
             if "=" in line and line[0] != "#")
    profile = {key: value.strip('"') for key, value in lines}
    # Off the SDK core and the device layer's CPUs, which kubelet's pool for Pods holds too.
    os.sched_setaffinity(0, {cpu for part in profile["S1U_KUBERNETES_CPUS"].split(",")
                             for cpu in range(int(part.split("-")[0]), int(part.split("-")[-1]) + 1)})
    orin = Orin(profile["S1U_ORIN_IP_ADDRESS"], profile["S1U_ORIN_USER"], profile["S1U_ROS_IP_ADDRESS"],
                os.environ["NODE_NAME"], profile["S1U_ORIN_STOPPED"], profile["S1U_ORIN_STOPPED_LAUNCHER"],
                os.environ.get("S1U_ORIN_RETIRED_UNITS", "").replace(",", " ").split(), profile["S1U_ORIN_NTP_NAMES"].split())
    print("Orin of %s at %s: payloads %s" % (orin.node, orin.address, ", ".join(
        "%s %s" % (name, version) for name, (version, _) in orin.payloads.items()) or "none"), flush=True)
    threading.Thread(target=orin.watch_cameras, daemon=True).start()
    threading.Thread(target=orin.watch_vr, daemon=True).start()
    orin.follow()


if __name__ == "__main__":
    main()
