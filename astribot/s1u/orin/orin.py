"""Each S1U robot's x86 keeps its own Orin, a container of the Addon s1u-robot: every minute it logs into the Orin
over the robot's internal network and makes it what the Addon declares; the whole description is
astribot/docs/s1u-robot.md. Standard library and the image's ssh only.

- the x86's uplink (s1u-orin-uplink.service, also handed to a new Orin as the Addon's bootstrap/orin-uplink.sh), the
  NTP names the Orin's start script waits for, the cameras' USB rule, people's ssh keys, the site's adb key;
- the vendor process S1U_ORIN_STOPPED ended and its launcher line commented out;
- the camera library patched to stamp each frame with when it was taken, the head on color and depth or color only
  as the Addon's headDepth says, the wrists at 1280x720 color only on its wristHighResolutionRobots
  (camera_timestamps.py), under the node tuner's lease like a payload, since it restarts the camera driver;
- the declared payloads (orinPayloads) as ~/rl/NAME.<version>, switched only when the node tuner allows it
  (/run/rlark/s1u/rollout), and each one's service health;
- the camera service's requests (orin_cameras.py) and VR headset adb probe (orin_vr.py).

The login is the Addon's secret orinAccessSecret at /orin-access (ssh_key, password, adb_key); the password reaches
only ssh's askpass and sudo's standard input. The Orin's host key is trusted on first use and kept on the Node
(s1u.rlark.io/orin-host-key); a changed one stops everything until a person confirms it
(s1u.rlark.io/orin-host-key-confirm) or RLark rotated it (rlark.io/entry-host-key). The state is on the Node: label
s1u.rlark.io/orin-state (ok | updating | no_access | unreachable | login_failed | identity_changed | payload_down |
time_chain_down | failed | removing | removed), annotation s1u.rlark.io/orin the whole state.
"""
import fcntl
import hashlib
import io
import json
import os
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
from pathlib import Path

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))  # kube.py, beside this directory
import camera_timestamps  # noqa: E402
import kube  # noqa: E402
import orin_cameras  # noqa: E402
import orin_vr  # noqa: E402

HERE = Path(__file__).resolve().parent
ACCESS = "/orin-access"
PAYLOADS = Path("/payloads")  # one directory per declared payload, filled by the init containers
# The trusted host key and serial as the Node last had them (public), on the robot's disk in a directory of root's:
# this container runs as root without any capability and writes only what root owns.
KEPT = "/state/orin_trust.json"
CAMERA_RULE = '/etc/udev/rules.d/70-s1u-camera.rules'
# The camera driver's stop and start one at a time across the Pod's containers (power.CAMERA_SWITCH): the video
# container's revival waits instead of starting the driver while the head is still away.
CAMERA_SWITCH = "/camera/driver-switch.lock"
HOST = "/host"  # the host's /run/rlark/s1u, the node profile's state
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
# A payload's service that restarted itself this recently is down; of its journal, this many characters a line.
RESTARTED_SECONDS, LOG_CHARACTERS = 300, 200
UPLINK = "s1u-orin-uplink.service"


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


class Orin:
    def __init__(self, address, user, robot_address, node, stopped, launcher, retired, ntp_names=(),
                 head=camera_timestamps.HEAD_SDK, wrist=camera_timestamps.WRIST_HIGH):
        self.address, self.user, self.node, self.stopped, self.launcher = address, user, node, stopped, launcher
        self.head, self.wrist = head, wrist  # the head camera's configuration file, the wrists' size (camera_timestamps.py)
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
        self.camera = {action: json.loads(Path(orin_cameras.CAMERAS + "/%s-result" % action).read_text())
                       for action in ("reset", "diagnose") if os.path.exists(orin_cameras.CAMERAS + "/%s-result" % action)}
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
    def api(self, method, path, body=None):
        with kube.request(method, path, body) as reply:
            return json.load(reply)

    def known(self):
        """(the trusted host key, the record of its trust), each None before the first."""
        # The Node is the record. Its last reading stays on the robot's disk for the time the cluster is away: the
        # x86's uplink is this Orin, and it is then that the Orin must still be kept.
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
                except OSError as error:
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
        kube.event("s1u-orin", "OrinHostKeyTrusted", "the Orin's ssh host key %s trusted (%s)" % (fingerprint, how))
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
        """Each answer on the Orin under its name: one that prints nothing does not move the others up a line."""
        script = "; ".join("echo %s=$(%s)" % item for item in questions.items())
        # The vendor's files are Chinese, and a line cut to its length may end inside a character.
        return dict(line.split("=", 1) for line in self.ssh(key, script).stdout.decode(errors="replace").splitlines() if "=" in line)

    def verify_host_key(self):
        """Check access secret and Orin SSH host key trust: (key, fingerprint, trust, identity, early_result)."""
        if not os.path.exists(ACCESS + "/password"):
            if os.environ["S1U_NODE_WANTED"] == "removed" and self.known()[0] is None:
                return None, None, None, None, dict(label="removed", error=None, waiting=None)
            return None, None, None, None, dict(label="no_access", reachable=False, error="the Addon's orinAccessSecret is not in the cluster")
        scanned = self.scan()
        if scanned is None:
            return None, None, None, None, dict(label="unreachable", reachable=False, error="no ssh at %s" % self.address)
        key, fingerprint = scanned
        known, trust = self.known()
        identity = "first" if known is None else "trusted" if known == key else "changed"
        if identity == "changed" and fingerprint in (self.confirm, self.rotated):
            trust, identity = self.trust(key, fingerprint, "confirmed" if self.confirm == fingerprint else "rotated by RLark"), "trusted"
        if identity == "changed":
            # Nothing more goes to this address, the password least of all, until a person confirms.
            listing = subprocess.run(["ssh-keygen", "-lf", "-"], input="%s %s" % (self.address, known),
                                     capture_output=True, text=True).stdout
            return None, None, None, None, dict(
                label="identity_changed", reachable=True, identity="changed", trust=trust,
                trusted_fingerprint=listing.split()[1], presented_fingerprint=fingerprint,
                error="the Orin's ssh host key changed: confirm the new one (annotation %s)" % CONFIRM)
        return key, fingerprint, trust, identity, None

    def ensure_access(self, key, result):
        """Ensure key-based SSH login, record hardware serial, and stop the banned vendor process; error dict or None."""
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
                kube.event("s1u-orin", "OrinReplaced", "another Orin answers (%s, was %s)" % (serial, self.serial))
            self.api("PATCH", "/api/v1/nodes/" + self.node, {"metadata": {"annotations": {SERIAL: serial}}})
            self.serial = serial
        result["serial"] = serial
        ended = self.ssh(key, "sed -i -E '\\#%s# s/^[^#]/#s1u-stopped# &/' ~/%s; pkill -e -f -- '%s' || true"
                         % (self.stopped, self.launcher, self.stopped)).stdout.decode().strip()
        if ended:
            print("Ended on the Orin: %s" % ended.replace("\n", "; "), flush=True)
        return None

    def reconcile(self):
        """One pass; the state's new fields, ``label`` among them."""
        key, fingerprint, trust, identity, early = self.verify_host_key()
        if early is not None:
            return early
        if os.environ["S1U_NODE_WANTED"] == "removed":
            return self.remove(key if identity == "trusted" else None)
        if identity == "first":
            trust = self.trust(key, fingerprint, "first use")
        result = dict(reachable=True, identity="trusted", trust=trust, trusted_fingerprint=fingerprint,
                      presented_fingerprint=None)
        login_error = self.ensure_access(key, result)
        if login_error is not None:
            return login_error
        steps = self.root(key, result)
        if os.path.exists(ACCESS + "/adb_key"):
            held = self.read(key, dict(adb_key="sha256sum ~/.android/adbkey_rlark 2>/dev/null | cut -c1-64"))
            if hashlib.sha256(Path(ACCESS + "/adb_key").read_bytes()).hexdigest() != held["adb_key"]:
                steps.append(self.ssh(key, "umask 077; mkdir -p ~/.android; cat > ~/.android/adbkey_rlark",
                                      Path(ACCESS + "/adb_key").read_bytes()))
        steps += self.operator_keys(key, result)
        waiting = self.place(key, steps, result)
        return self.summarize(result, steps, waiting)

    def summarize(self, result, steps, waiting):
        """Pick the pass's final label and error from the steps taken, payload health and Orin time chain."""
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

    def probe_facts(self, key):
        """Run the shipped orin_facts.sh once on the Orin and parse its key=value lines."""
        args = " ".join([UPLINK, CAMERA_RULE, self.robot_address, *self.retired])
        out = self.ssh(key, "sh -s " + args, (HERE / "orin_facts.sh").read_bytes()).stdout.decode(errors="replace")
        return dict(line.split("=", 1) for line in out.splitlines() if "=" in line)

    def root(self, key, result):
        """What only root places: the x86's uplink, the units the Addon retires, the cameras' USB rule. The steps
        taken."""
        read = self.probe_facts(key)
        result["vendor_ros"] = read.get("vendor_ros", "")
        result["versions"] = dict(camera_driver=read.get("camera_driver", ""), head_firmware=read.get("head_firmware", ""))
        result["time_chain_running"] = read.get("time_chain_running", "")
        result["time_chain_down"] = read.get("time_chain", "")
        result["time_chain_log"] = ("%s; NTP step: %s" % (read.get("time_chain_log", ""), read.get("time_chain_ntp", ""))
                                    if result["time_chain_down"] else "")
        if read.get("host_keys", "").strip(","):  # none read is no keys, not an empty record of them
            Path(HOST + "/orin_host_keys").write_text(read["host_keys"].strip(",").replace(",", "\n") + "\n")
        Path(HOST + "/orin_addresses").write_text(read["addresses"] + "\n")
        result["uplink_addresses"] = read["addresses"].split()
        result["power_mode"] = read.get("power_mode", "")
        library, head, wrist = (read.get("camera_library", "").split() + [""] * 3)[:3]
        result["camera_timestamps"] = (
            "patched" if library in camera_timestamps.PATCHED and (head, wrist) == (self.head, self.wrist)
            else "vendor" if library in camera_timestamps.BUILDS or library in camera_timestamps.PATCHED
            else "unknown library %s" % library)
        steps = []
        if result["time_chain_down"]:
            # Started as the vendor's script starts them, on the interface towards the x86.
            device = "$(ip route get %s | grep -o 'dev [^ ]*' | cut -d' ' -f2)" % self.robot_address
            commands = dict(ptp4l="ptp4l -i %s -s -m -H --tx_timestamp_timeout 100" % device,
                            phc2sys="phc2sys -s %s -c CLOCK_REALTIME -w -m -S 1.0" % device)
            for name in result["time_chain_down"].split():
                steps.append(self.sudo(key, "sh -c \"setsid nohup %s > /tmp/s1u-%s.log 2>&1 < /dev/null &\"" % (commands[name], name)))
            print("The Orin's time chain started: %s" % result["time_chain_down"], flush=True)
        # The vendor starts its accessory monitor once, when the Orin boots and the x86's master answers: an x86 that
        # restarts alone leaves it running but unknown to the new master, and the camera driver can no longer be
        # started. Given a minute (or ten after boot) to register itself, it is started again as the vendor starts it.
        monitor, age, uptime = (read.get("accessory_monitor") or "unreached -1 0").split()
        if monitor == "unregistered" and (int(age) >= 60 or int(age) < 0 and int(uptime) >= 600):
            steps.append(self.ssh(key, (
                "pkill -f '^python3 .*acc_system_monitor.py'; cd ~/astribot_workspace/astribot_scripts && setsid bash -c "
                "'export ROS_MASTER_URI=http://{1}:11311 ROS_IP={0} ROS_HOSTNAME={0} ASTRIBOT_ROS=1 "
                "ASTRIBOT_ROS_INSTALL_PATH=/opt/ros/noetic ASTRIBOT_CAMERA_INFO_PATH=/etc/config/camera_info.json "
                "ASTRIBOT_CAMERA_INSTALL_PATH=$HOME/astribot_workspace/astribot_device_driver/astribot_camera_abs; "
                "source /opt/ros/noetic/setup.sh; exec python3 acc_system_monitor.py' > /tmp/s1u-accessory-monitor.log "
                "2>&1 < /dev/null &").format(self.address, self.robot_address)))
            print("The vendor's accessory monitor started again: unknown to the x86's master (process age %ss)" % age,
                  flush=True)
        placed = (read["unit"] == hashlib.sha256((HERE / UPLINK).read_bytes()).hexdigest()
                  and read["active"] == "active" and read["forwarding"] == "1")
        if not placed or read["retired"]:
            # A retired unit's stop deletes the forwarding rules this one holds too: this one starts again at once.
            retire = "".join("systemctl disable --now --quiet %s.service; rm -f /etc/systemd/system/%s.service; " % (unit, unit)
                             for unit in read["retired"].split())
            steps.append(self.upload(key, "~/rl/.s1u-orin-uplink.sh", uplink_setup().encode()))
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
        rules = ['SUBSYSTEM=="usb", ATTR{idVendor}=="%s", OWNER="%s", MODE="0660"' % (vendor, uid) for vendor in orin_cameras.CAMERA_VENDORS]
        if read["camera"] != " ".join(rules):  # as read: the file's lines on one
            steps.append(self.upload(key, "~/rl/.s1u-camera.rules", "".join(rule + "\n" for rule in rules).encode()))
            # Taken out again when udev did not take it: the next pass sees no rule and tries again.
            steps.append(self.sudo(key, "sh -c 'install -m 644 ~%s/rl/.s1u-camera.rules %s && udevadm control --reload-rules%s "
                                        "|| { rm -f %s; exit 1; }'" % (self.user, CAMERA_RULE, "".join(
                                            " && udevadm trigger --subsystem-match=usb --attr-match=idVendor=%s" % vendor
                                            for vendor in orin_cameras.CAMERA_VENDORS), CAMERA_RULE)))
        return steps

    def place(self, key, steps, result):
        """The declared payloads at their versions, those no longer declared removed, the MAXN power mode, the camera
        timestamps. What waits, or ""."""
        held = Path(HOST + "/rollout")
        held = "" if held.exists() and held.read_text().startswith("allowed") else "the robot's maintenance"
        on = self.read(key, dict(declared="cat ~/rl/.rlark-payloads 2>/dev/null | xargs", **{
            name: "cat ~/rl/%s/VERSION 2>/dev/null" % name for name in self.payloads}))
        states, waiting = {}, []
        if result["power_mode"] != "0000":
            # The cameras' decode and JPEG encode run on the Orin's CPUs: a lower mode (fewer, slower cores) delays every
            # image. Mode 0 is MAXN on the AGX Orin; leaving a mode with another memory clock takes a reboot (--force
            # does it), so the switch waits for the robot's maintenance like a payload's. nvpmodel keeps it after.
            if held:
                waiting.append("the MAXN power mode starts with %s" % held)
            else:
                steps.append(self.sudo(key, "nvpmodel -m 0 --force"))
                print("The Orin's power mode set to MAXN (was %s)" % result["power_mode"], flush=True)
        if result["camera_timestamps"] == "vendor":
            if held:
                waiting.append("the camera timestamps start with %s" % held)
            else:
                with open(CAMERA_SWITCH, "w") as lock:
                    fcntl.flock(lock, fcntl.LOCK_EX)
                    steps.append(self.ssh(key, "python3 - apply %s %s" % (self.head, self.wrist),
                                          Path(camera_timestamps.__file__).read_bytes()))
                print("The camera library patched, the head on %s and the wrists at %s; the camera container starts the "
                      "driver" % (self.head, self.wrist), flush=True)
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
        where this Orin was never trusted. The uplink stays: it is the robot's way to the site."""
        if key is None or self.ssh(key, "true").returncode:
            return dict(label="removed", error=None, waiting=None)
        declared = self.read(key, dict(declared="cat ~/rl/.rlark-payloads 2>/dev/null | xargs"))["declared"].split()
        steps = [step for name in declared for step in self.drop(key, name)]
        steps.append(self.ssh(key, "python3 - restore %s %s" % (self.address, self.robot_address),
                              Path(camera_timestamps.__file__).read_bytes()))
        steps += [self.sudo(key, "sh -c \"rm -f %s && udevadm control --reload-rules && sed -i '/ # s1u-robot$/d' "
                                 "/etc/hosts\"" % CAMERA_RULE), self.ssh(key, (
            "rm -f ~/rl/.rlark-payloads ~/.android/adbkey_rlark; sed -i 's/^#s1u-stopped# //' ~/%s; "
            "sed -i -e '/ s1u-robot$/d' -e '/%s/d' ~/.ssh/authorized_keys" % (self.launcher, OPERATOR)))]
        failed = next((step for step in steps if step.returncode), None)
        if failed:
            return dict(label="failed", error=failed.stderr.decode(errors="replace")[-300:])
        self.api("PATCH", "/api/v1/nodes/" + self.node, {"metadata": {"annotations": {HOST_KEY: None, TRUST: None, SERIAL: None}}})
        Path(KEPT).unlink(missing_ok=True)
        print("Removed from the Orin: the payloads, the vendor's camera files, the cameras' USB rule, the adb key, people's keys and this x86's login", flush=True)
        return dict(label="removed", error=None, waiting=None)

    def follow(self):
        while True:
            try:
                result = self.reconcile()
            except Exception as error:  # the API server or ssh itself: reported like any other failure
                result = dict(label="failed", error="%s: %s" % (type(error).__name__, error))
            before = self.state.get("label")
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
            self.wake.wait(min(PERIOD_SECONDS * 2 ** self.state["failures"], LONGEST_SECONDS))
            self.wake.clear()


def main():
    if "--uplink-setup" in sys.argv:
        print(uplink_setup(), end="")
        return
    profile = kube.profile(os.environ["S1U_NODE_PROFILE"])
    # Off the SDK core and the device layer's CPUs, which kubelet's pool for Pods holds too.
    os.sched_setaffinity(0, kube.cpus(profile["S1U_KUBERNETES_CPUS"]))
    orin = Orin(profile["S1U_ORIN_IP_ADDRESS"], profile["S1U_ORIN_USER"], profile["S1U_ROS_IP_ADDRESS"],
                os.environ["NODE_NAME"], profile["S1U_ORIN_STOPPED"], profile["S1U_ORIN_STOPPED_LAUNCHER"],
                os.environ.get("S1U_ORIN_RETIRED_UNITS", "").replace(",", " ").split(), profile["S1U_ORIN_NTP_NAMES"].split(),
                camera_timestamps.HEAD_SDK if os.environ["S1U_HEAD_DEPTH"] == "true" else camera_timestamps.HEAD_COLOR,
                camera_timestamps.WRIST_HIGH if os.environ["NODE_NAME"] in os.environ["S1U_WRIST_HIGH_RESOLUTION_ROBOTS"].replace(" ", "").split(",")
                else camera_timestamps.WRIST_VENDOR)
    print("Orin of %s at %s: payloads %s" % (orin.node, orin.address, ", ".join(
        "%s %s" % (name, version) for name, (version, _) in orin.payloads.items()) or "none"), flush=True)
    threading.Thread(target=orin_cameras.watch_cameras, args=(orin,), daemon=True).start()
    threading.Thread(target=orin_vr.watch_vr, args=(orin, ACCESS), daemon=True).start()
    orin.follow()


if __name__ == "__main__":
    main()
