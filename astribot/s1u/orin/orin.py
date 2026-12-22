"""Each S1U robot's x86 keeps its own Orin, a container of the Addon s1u-robot: every minute it logs into the Orin
over the robot's internal network and makes it what the Addon declares; the whole description is
astribot/docs/s1u-robot.md. Standard library and the image's ssh only.

- the x86's uplink (s1u-orin-uplink.service, also handed to a new Orin as the Addon's bootstrap/orin-uplink.sh), the
  NTP names the Orin's start script waits for, the cameras' USB rule, people's ssh keys, the site's adb key;
- the vendor process S1U_ORIN_STOPPED ended and its launcher line commented out;
- the camera library patched to stamp each frame with when it was taken, the head on color and depth or color only
  as the Addon's headDepth says, the wrists at 1280x720 color only, the head's stream kept over USB errors (uvckeep.c)
  unless headStreamKeeper is off,
  all by camera_timestamps.py, under the node tuner's lease like a payload, since it restarts the camera driver;
- the declared payloads (orinPayloads) as ~/rl/NAME.<version>, switched only when the node tuner allows it
  (/run/rlark/s1u/rollout), and each one's service health;
- the camera service's requests (orin_cameras.py) and VR headset adb probe (orin_vr.py).

What the Orin's system must have is orin_host.py's, what it switches to under the lease orin_payloads.py's; the programs
that run on the Orin itself are camera_timestamps.py and those in remote/.

The login is the Addon's secret orinAccessSecret at /orin-access (ssh_key, password, adb_key); the password reaches
only ssh's askpass and sudo's standard input. The Orin's host key is trusted on first use and kept on the Node
(s1u.rlark.io/orin-host-key); a changed one stops everything until a person confirms it
(s1u.rlark.io/orin-host-key-confirm) or RLark rotated it (rlark.io/entry-host-key). The state is on the Node: label
s1u.rlark.io/orin-state (ok | updating | no_access | unreachable | login_failed | identity_changed | payload_down |
time_chain_down | failed | removing | removed), annotation s1u.rlark.io/orin the whole state.
"""
import hashlib
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))  # kube.py, beside this directory
import camera_timestamps  # noqa: E402
import kube  # noqa: E402
import orin_cameras  # noqa: E402
import orin_host  # noqa: E402
import orin_payloads  # noqa: E402
import orin_vr  # noqa: E402

HERE = Path(__file__).resolve().parent
ACCESS = "/orin-access"
PAYLOADS = Path("/payloads")  # one directory per declared payload, filled by the init containers
# The trusted host key and serial as the Node last had them (public), on the robot's disk in a directory of root's:
# this container runs as root without any capability and writes only what root owns.
KEPT = "/state/orin_trust.json"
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
RESTARTED_SECONDS = 300  # a payload's service that restarted itself this recently is down
# The states that are no failure of the pass: the next one is a minute later, not backed off.
REACHED = ("ok", "updating", "payload_down", "time_chain_down", "removing", "removed", "identity_changed")
LISTED = "grep '%s' ~/.ssh/authorized_keys 2>/dev/null | tr '\\n' ','" % OPERATOR
PLACE_KEYS = ("umask 077; mkdir -p ~/.ssh; touch ~/.ssh/authorized_keys; { grep -v '%s' ~/.ssh/authorized_keys; cat; } "
              "> ~/.ssh/authorized_keys.rlark && mv ~/.ssh/authorized_keys.rlark ~/.ssh/authorized_keys" % OPERATOR)
AUTHORIZE = ('umask 077; mkdir -p ~/.ssh; line=$(cat); grep -qxF "$line" ~/.ssh/authorized_keys 2>/dev/null '
             '|| echo "$line" >> ~/.ssh/authorized_keys')


def said(step):
    """The end of what a failed command on the Orin printed, for the state's error."""
    return step.stderr.decode(errors="replace")[-300:]


def fingerprint_of(line):
    """The fingerprint of a known_hosts line's key."""
    listing = subprocess.run(["ssh-keygen", "-lf", "-"], input=line, capture_output=True, text=True).stdout
    return listing.split()[1]


def payloads_down(payloads):
    """Each payload whose service is not active, or is and restarted itself lately, in a line."""
    down = []
    for name, versions in payloads.items():
        health = versions.get("health")
        if not health:  # not on its declared version yet
            continue
        restarted = health["restarts"] and health["age"] < RESTARTED_SECONDS
        if health["active"] != "active" or restarted:
            down.append("%s: %s (%s), %d automatic restarts, %d s in this state" % (
                name, health["active"], health["sub"], health["restarts"], health["age"]))
    return down


class Orin:
    def __init__(self, profile, head, uvckeep):
        """``profile``: the node profile's values; ``head``: the head camera's configuration file (camera_timestamps.py);
        ``uvckeep``: its stream keeper's library, built from uvckeep.c, b"" for none."""
        self.address, self.user, self.head = profile["S1U_ORIN_IP_ADDRESS"], profile["S1U_ORIN_USER"], head
        self.uvckeep = uvckeep
        self.robot_address = profile["S1U_ROS_IP_ADDRESS"]
        self.stopped, self.launcher = profile["S1U_ORIN_STOPPED"], profile["S1U_ORIN_STOPPED_LAUNCHER"]
        # The Orin's /etc/hosts lines that send its NTP names to the x86.
        self.ntp_hosts = "".join("%s %s # s1u-robot\n" % (self.robot_address, name)
                                 for name in profile["S1U_ORIN_NTP_NAMES"].split())
        environment = dict(S1U_ROS_IP_ADDRESS=self.robot_address, S1U_ORIN_IP_ADDRESS=self.address, S1U_ORIN_USER=self.user)
        self.payloads = {path.name: orin_payloads.payload(path, environment)
                         for path in sorted(PAYLOADS.iterdir()) if path.is_dir()} if PAYLOADS.is_dir() else {}
        self.state = dict(reachable=False, identity=None, trust=None, failures=0,
                          payloads={name: dict(wanted=version) for name, (version, _) in self.payloads.items()})
        # The camera reset and diagnosis last done, as their results in the Pod's shared directory say: a request done
        # before this container restarted is not done again. The camera thread's own: each pass copies it to the state.
        self.camera = {}
        for action in ("reset", "diagnose"):
            result = Path(orin_cameras.CAMERAS + "/%s-result" % action)
            if result.exists():
                self.camera[action] = json.loads(result.read_text())
        self.serial = None  # the Orin's hardware serial as the Node records it (known)
        self.kept = None  # the Node's record of the Orin as last written to KEPT
        self.confirm = None  # the fingerprint a person confirmed on the Node
        self.rotated = None  # the fingerprint of the key RLark gave the Orin, as the Node says
        self.directory = tempfile.mkdtemp(dir="/dev/shm")
        self.askpass = self.directory + "/askpass"
        Path(self.askpass).write_text("#!/bin/sh\nexec cat %s/password\n" % ACCESS)
        os.chmod(self.askpass, 0o700)

    # The cluster: this robot's Node holds the trusted host key and shows the state.
    def known(self):
        """(the trusted host key, the record of its trust), each None before the first."""
        # The Node is the record. Its last reading stays on the robot's disk for the time the cluster is away: the
        # x86's uplink is this Orin, and it is then that the Orin must still be kept.
        try:
            annotations = kube.node_metadata().get("annotations", {})
        except OSError:
            if not os.path.exists(KEPT):
                raise
            self.kept = json.loads(Path(KEPT).read_text())
        else:
            self.confirm, self.rotated = annotations.get(CONFIRM), annotations.get(ROTATED)
            self.keep(dict(key=annotations.get(HOST_KEY), trust=json.loads(annotations.get(TRUST, "null")),
                           serial=annotations.get(SERIAL)))
        self.serial = self.kept["serial"]
        return self.kept["key"], self.kept["trust"]

    def keep(self, record):
        """The Node's record of the Orin on the robot's disk too, for the passes while the cluster is away."""
        if record != self.kept:
            try:
                Path(KEPT).write_text(json.dumps(record))
            except OSError as error:
                print("The Orin's record is not kept on the robot (no pass while the cluster is away): %s" % error,
                      flush=True)
        self.kept = record

    def trust(self, key, fingerprint, how):
        """The Orin's host key from now on, with who trusted it and when on the Node and as an Event."""
        record = dict(fingerprint=fingerprint, at=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), how=how)
        kube.patch_node(dict(annotations={HOST_KEY: key, TRUST: json.dumps(record), CONFIRM: None}))
        # The robot's copy follows at once: a pass while the cluster is away must not hold the earlier key.
        self.keep(dict(key=key, trust=record, serial=self.serial))
        kube.event("s1u-orin", "OrinHostKeyTrusted", "the Orin's ssh host key %s trusted (%s)" % (fingerprint, how))
        return record

    # The Orin.
    def scan(self):
        """(host key, fingerprint) the address presents now, or None."""
        line = subprocess.run(["ssh-keyscan", "-T", "5", "-t", "ed25519", self.address],
                              capture_output=True, text=True).stdout.strip()
        return (line.split(None, 1)[1], fingerprint_of(line)) if line else None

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

    def run(self, key, program, *arguments):
        """``program``, a file beside this one, as the account on the Orin, sent on standard input."""
        interpreter = "python3 -" if program.endswith(".py") else "sh -s"
        return self.ssh(key, " ".join([interpreter, *arguments]), (HERE / program).read_bytes())

    def read(self, key, questions):
        """Each answer on the Orin under its name: one that prints nothing does not move the others up a line."""
        script = "; ".join("echo %s=$(%s)" % item for item in questions.items())
        # The vendor's files are Chinese, and a line cut to its length may end inside a character.
        lines = self.ssh(key, script).stdout.decode(errors="replace").splitlines()
        return dict(line.split("=", 1) for line in lines if "=" in line)

    def reconcile(self):
        """One pass; the state's new fields, ``label`` among them."""
        removed = os.environ["S1U_NODE_WANTED"] == "removed"
        if not os.path.exists(ACCESS + "/password"):
            if removed and self.known()[0] is None:
                return dict(label="removed", error=None, waiting=None)
            return dict(label="no_access", reachable=False, error="the Addon's orinAccessSecret is not in the cluster")
        scanned = self.scan()
        if scanned is None:
            return dict(label="unreachable", reachable=False, error="no ssh at %s" % self.address)
        key, fingerprint = scanned
        trusted, trust = self.known()
        if trusted not in (None, key) and fingerprint in (self.confirm, self.rotated):
            trust = self.trust(key, fingerprint, "confirmed" if self.confirm == fingerprint else "rotated by RLark")
            trusted = key
        if trusted not in (None, key):
            # Nothing more goes to this address, the password least of all, until a person confirms.
            return dict(label="identity_changed", reachable=True, identity="changed", trust=trust,
                        trusted_fingerprint=fingerprint_of("%s %s" % (self.address, trusted)),
                        presented_fingerprint=fingerprint,
                        error="the Orin's ssh host key changed: confirm the new one (annotation %s)" % CONFIRM)
        if removed:
            return self.remove(trusted)
        if trusted is None:
            trust = self.trust(key, fingerprint, "first use")
        return self.converge(key, dict(reachable=True, identity="trusted", trust=trust, trusted_fingerprint=fingerprint,
                                       presented_fingerprint=None))

    def converge(self, key, result):
        """The trusted Orin made what the Addon declares: ``result`` with what was found and the label."""
        refused = self.log_in(key)
        if refused:
            return dict(result, label="login_failed", error=refused)
        result["serial"] = self.record_serial(key)
        self.end_stopped_process(key)
        steps = orin_host.keep_host(self, key, result)
        steps += self.place_adb_key(key)
        steps += self.place_operator_keys(key, result)
        waiting = orin_payloads.place(self, key, steps, result) or None
        failed = next((step for step in steps if step.returncode), None)
        if failed:
            return dict(result, label="failed", error=said(failed))
        down = payloads_down(result["payloads"])
        if down:
            return dict(result, label="payload_down", error="; ".join(down), waiting=waiting)
        if result.get("time_chain_down"):
            error = ("%s does not run on the Orin: its clock does not follow the x86 (the vendor's monitor reports 12260000); "
                     "its start script's log: %s" % (result["time_chain_down"], result["time_chain_log"] or "none"))
            return dict(result, label="time_chain_down", error=error, waiting=waiting)
        return dict(result, label="updating" if waiting else "ok", error=None, waiting=waiting)

    def log_in(self, key):
        """The site's ssh key authorized on the Orin, by the password the first time: why it is not, or ""."""
        if self.ssh(key, "true").returncode == 0:
            return ""
        public = subprocess.run(["ssh-keygen", "-y", "-f", ACCESS + "/ssh_key"], capture_output=True,
                                text=True, check=True).stdout.strip() + " s1u-robot"
        login = self.ssh(key, AUTHORIZE, public.encode(), True)
        if login.returncode:
            return said(login)
        print("First login to the Orin by password: the site's ssh key is authorized there now", flush=True)
        return ""

    def record_serial(self, key):
        """Which Orin this is: its hardware serial (the ssh host key is the vendor image's, the same on every Orin)."""
        serial = self.ssh(key, "tr -d '\\0' < /proc/device-tree/serial-number").stdout.decode().strip()
        if serial and serial != self.serial:
            if self.serial:
                kube.event("s1u-orin", "OrinReplaced", "another Orin answers (%s, was %s)" % (serial, self.serial))
            kube.patch_node(dict(annotations={SERIAL: serial}))
            self.serial = serial
        return serial

    def end_stopped_process(self, key):
        """S1U_ORIN_STOPPED ended, and its line in the vendor's launcher commented out."""
        ended = self.ssh(key, "sed -i -E '\\#%s# s/^[^#]/#s1u-stopped# &/' ~/%s; pkill -e -f -- '%s' || true"
                         % (self.stopped, self.launcher, self.stopped)).stdout.decode().strip()
        if ended:
            print("Ended on the Orin: %s" % ended.replace("\n", "; "), flush=True)

    def place_adb_key(self, key):
        """The site's adb key as the account's, where the Addon has one."""
        if not os.path.exists(ACCESS + "/adb_key"):
            return []
        wanted = Path(ACCESS + "/adb_key").read_bytes()
        held = self.read(key, dict(adb_key="sha256sum ~/.android/adbkey_rlark 2>/dev/null | cut -c1-64"))
        if held["adb_key"] == hashlib.sha256(wanted).hexdigest():
            return []
        return [self.ssh(key, "umask 077; mkdir -p ~/.android; cat > ~/.android/adbkey_rlark", wanted)]

    def place_operator_keys(self, key, result):
        """People's keys as the account's (the steps taken), and the Orin's own keys in ``result``."""
        wanted = []
        if os.path.exists(SSH_KEYS):
            wanted = sorted(line for line in Path(SSH_KEYS).read_text().splitlines() if line.strip())
        read = self.read(key, dict(placed=LISTED,
                                   host="cut -d' ' -f1,2 /etc/ssh/ssh_host_*_key.pub | tr '\\n' ','",
                                   clients="cut -d' ' -f1,2 ~/.ssh/id_*.pub 2>/dev/null | tr '\\n' ','"))
        placed, host, clients = (sorted(line for line in read.get(name, "").split(",") if line)
                                 for name in ("placed", "host", "clients"))
        result["ssh_keys"] = dict(account=self.user, address=self.address, host=host, clients=clients)
        if placed == wanted:
            return []
        print("People's ssh keys on the Orin: %d" % len(wanted), flush=True)
        return [self.ssh(key, PLACE_KEYS, "".join(line + "\n" for line in wanted).encode())]

    def remove(self, key):
        """Takes back what converge placed on the Orin, the x86's login last; ``key`` is the trusted host key, None
        where this Orin was never trusted. The uplink stays: it is the robot's way to the site."""
        if key is None or self.ssh(key, "true").returncode:
            return dict(label="removed", error=None, waiting=None)
        declared = self.read(key, dict(declared="cat ~/rl/.rlark-payloads 2>/dev/null | xargs"))["declared"].split()
        steps = [step for name in declared for step in orin_payloads.drop(self, key, name)]
        steps += [
            self.run(key, "camera_timestamps.py", "restore", self.address, self.robot_address),
            self.sudo(key, "sh -c \"rm -f %s && udevadm control --reload-rules && sed -i '/ # s1u-robot$/d' /etc/hosts\""
                      % orin_host.CAMERA_RULE),
            self.ssh(key, "rm -f ~/rl/.rlark-payloads ~/.android/adbkey_rlark; sed -i 's/^#s1u-stopped# //' ~/%s; "
                          "sed -i -e '/ s1u-robot$/d' -e '/%s/d' ~/.ssh/authorized_keys" % (self.launcher, OPERATOR))]
        failed = next((step for step in steps if step.returncode), None)
        if failed:
            return dict(label="failed", error=said(failed))
        kube.patch_node(dict(annotations={HOST_KEY: None, TRUST: None, SERIAL: None}))
        Path(KEPT).unlink(missing_ok=True)
        print("Removed from the Orin: the payloads, the vendor's camera files, the cameras' USB rule, the adb key, people's "
              "keys and this x86's login", flush=True)
        return dict(label="removed", error=None, waiting=None)

    def follow(self):
        while True:
            try:
                result = self.reconcile()
            except Exception as error:  # the API server or ssh itself: reported like any other failure
                result = dict(label="failed", error="%s: %s" % (type(error).__name__, error))
            ssh_keys = result.pop("ssh_keys", None)
            changed = result["label"] != self.state.get("label")
            if changed:  # one line per change, none while an Orin stays off
                print("Orin: %s%s" % (result["label"], ": %s" % result["error"] if result.get("error") else ""), flush=True)
            cameras = {"camera_" + action: done for action, done in self.camera.items()}
            self.state = dict(self.state, **result, **cameras, checked_at=time.time(),
                              since=time.time() if changed else self.state["since"],
                              failures=0 if result["label"] in REACHED else self.state["failures"] + 1)
            annotations = {STATE_ALL: json.dumps(self.state)}
            if ssh_keys:
                annotations[SSH_KEYS_ANNOTATION] = json.dumps(ssh_keys)
            try:
                kube.patch_node(dict(labels={STATE: result["label"]}, annotations=annotations))
            except OSError:
                pass  # written at the next pass
            time.sleep(min(PERIOD_SECONDS * 2 ** self.state["failures"], LONGEST_SECONDS))


def main():
    if "--uplink-setup" in sys.argv:
        print(orin_host.uplink_setup(), end="")
        return
    profile = kube.profile(os.environ["S1U_NODE_PROFILE"])
    # Off the SDK core and the device layer's CPUs, which kubelet's pool for Pods holds too.
    os.sched_setaffinity(0, kube.cpus(profile["S1U_KUBERNETES_CPUS"]))
    depth = os.environ["S1U_HEAD_DEPTH"] == "true"
    orin = Orin(profile, camera_timestamps.HEAD_SDK if depth else camera_timestamps.HEAD_COLOR,
                Path(__file__).with_name("uvckeep.so").read_bytes() if os.environ["S1U_HEAD_STREAM_KEEPER"] == "true" else b"")
    print("Orin of %s at %s: payloads %s" % (os.environ["NODE_NAME"], orin.address, ", ".join(
        "%s %s" % (name, version) for name, (version, _) in orin.payloads.items()) or "none"), flush=True)
    threading.Thread(target=orin_cameras.watch_cameras, args=(orin,), daemon=True).start()
    threading.Thread(target=orin_vr.watch_vr, args=(orin, ACCESS), daemon=True).start()
    orin.follow()


if __name__ == "__main__":
    main()
