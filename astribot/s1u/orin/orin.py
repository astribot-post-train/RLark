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

What the Orin's system must have is orin_host.py's, its account's keys orin_keys.py's, what it switches to under the
lease orin_payloads.py's; the programs that run on the Orin itself are camera_timestamps.py and those in remote/, which
the robot's return to its vendor runs there as well (orin_release.py).

The login (orin_ssh.py) is the Addon's secret orinAccessSecret at /orin-access. The Orin's host key (orin_trust.py) is
trusted on first use and kept on the Node (s1u.rlark.io/orin-host-key); a changed one stops everything until a person
confirms it
(s1u.rlark.io/orin-host-key-confirm) or RLark rotated it (rlark.io/entry-host-key). The state is on the Node: label
s1u.rlark.io/orin-state (ok | updating | no_access | unreachable | login_failed | identity_changed | payload_down |
time_chain_down | failed | removing | removed), annotation s1u.rlark.io/orin the whole state.
"""
import json
import os
import sys
import threading
import time
from pathlib import Path

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))  # kube.py, beside this directory
import camera_timestamps  # noqa: E402
import kube  # noqa: E402
import orin_cameras  # noqa: E402
import orin_host  # noqa: E402
import orin_keys  # noqa: E402
import orin_payloads  # noqa: E402
import orin_release  # noqa: E402
import orin_ssh  # noqa: E402
import orin_trust  # noqa: E402
import orin_vr  # noqa: E402
from orin_ssh import Login, fingerprint_of, said, script  # noqa: E402
from orin_trust import Trust  # noqa: E402

PAYLOADS = Path("/payloads")  # one directory per declared payload, filled by the init containers
STATE, STATE_ALL = "s1u.rlark.io/orin-state", "s1u.rlark.io/orin"
PERIOD_SECONDS, LONGEST_SECONDS = 60, 900
# The states that are no failure of the pass: the next one is a minute later, not backed off.
REACHED = ("ok", "updating", "payload_down", "time_chain_down", "removing", "removed", "identity_changed")


class Orin:
    def __init__(self, profile, head, uvckeep):
        """``profile``: the node profile's values; ``head``: the head camera's configuration file
        (camera_timestamps.py); ``uvckeep``: its stream keeper's library, built from uvckeep.c, b"" for none."""
        self.login, self.trust = Login(profile["S1U_ORIN_IP_ADDRESS"], profile["S1U_ORIN_USER"]), Trust()
        self.head, self.uvckeep = head, uvckeep
        self.robot_address = profile["S1U_ROS_IP_ADDRESS"]
        self.stopped, self.launcher = profile["S1U_ORIN_STOPPED"], profile["S1U_ORIN_STOPPED_LAUNCHER"]
        # The Orin's /etc/hosts lines that send its NTP names to the x86.
        self.ntp_hosts = "".join("%s %s # s1u-robot\n" % (self.robot_address, name)
                                 for name in profile["S1U_ORIN_NTP_NAMES"].split())
        environment = dict(S1U_ROS_IP_ADDRESS=self.robot_address, S1U_ORIN_IP_ADDRESS=self.login.address,
                           S1U_ORIN_USER=self.login.user)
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

    def reconcile(self):
        """One pass; the state's new fields, ``label`` among them."""
        removed = os.environ["S1U_NODE_WANTED"] == "removed"
        if not os.path.exists(orin_ssh.ACCESS + "/password"):
            if removed and self.trust.known()[0] is None:
                return dict(label="removed", error=None, waiting=None)
            return dict(label="no_access", reachable=False, error="the Addon's orinAccessSecret is not in the cluster")
        scanned = self.login.scan()
        if scanned is None:
            return dict(label="unreachable", reachable=False, error="no ssh at %s" % self.login.address)
        key, fingerprint = scanned
        trusted, trust = self.trust.known()
        if trusted not in (None, key) and fingerprint in (self.trust.confirm, self.trust.rotated):
            how = "confirmed" if self.trust.confirm == fingerprint else "rotated by RLark"
            trust = self.trust.accept(key, fingerprint, how)
            trusted = key
        if trusted not in (None, key):
            # Nothing more goes to this address, the password least of all, until a person confirms.
            return dict(label="identity_changed", reachable=True, identity="changed", trust=trust,
                        trusted_fingerprint=fingerprint_of("%s %s" % (self.login.address, trusted)),
                        presented_fingerprint=fingerprint,
                        error="the Orin's ssh host key changed: confirm the new one (annotation %s)"
                              % orin_trust.CONFIRM)
        if removed:
            return self.remove(trusted)
        if trusted is None:
            trust = self.trust.accept(key, fingerprint, "first use")
        return self.converge(key, dict(reachable=True, identity="trusted", trust=trust, trusted_fingerprint=fingerprint,
                                       presented_fingerprint=None))

    def converge(self, key, result):
        """The trusted Orin made what the Addon declares: ``result`` with what was found and the label."""
        refused = orin_keys.log_in(self, key)
        if refused:
            return dict(result, label="login_failed", error=refused)
        result["serial"] = self.login.ssh(key, "tr -d '\\0' < /proc/device-tree/serial-number").stdout.decode().strip()
        self.trust.record_serial(result["serial"])
        self.end_stopped_process(key)
        steps = orin_host.keep_host(self, key, result)
        steps += orin_keys.place_adb_key(self, key)
        steps += orin_keys.place_operator_keys(self, key, result)
        placed, waiting = orin_payloads.place(self, key, result)
        steps += placed
        failed = next((step for step in steps if step.returncode), None)
        if failed:
            return dict(result, label="failed", error=said(failed))
        down = orin_payloads.down(result["payloads"])
        if down:
            return dict(result, label="payload_down", error="; ".join(down), waiting=waiting)
        if result.get("time_chain_down"):
            error = ("%s does not run on the Orin: its clock does not follow the x86 (the vendor's monitor reports "
                     "12260000); its start script's log: %s" % (
                         result["time_chain_down"], result["time_chain_log"] or "none"))
            return dict(result, label="time_chain_down", error=error, waiting=waiting)
        return dict(result, label="updating" if waiting else "ok", error=None, waiting=waiting)

    def end_stopped_process(self, key):
        """S1U_ORIN_STOPPED ended, and its line in the vendor's launcher commented out."""
        ended = self.login.run(key, "remote/end_stopped.sh", self.stopped, self.launcher).stdout.decode().strip()
        if ended:
            print("Ended on the Orin: %s" % ended.replace("\n", "; "), flush=True)

    def remove(self, key):
        """Takes back what converge placed on the Orin, the x86's login last; ``key`` is the trusted host key, None
        where this Orin was never trusted. The uplink stays: it is the robot's way to the site."""
        if key is None or self.login.ssh(key, "true").returncode:
            return dict(label="removed", error=None, waiting=None)
        listed = self.login.read(key, dict(declared=orin_payloads.DECLARED))["declared"]
        steps = [step for name in listed.split() for step in orin_payloads.drop(self, key, name)]
        restored = self.login.run(key, "remote/restore_camera_files.py",
                                  camera_timestamps.changed_files())
        steps.append(restored)
        if not restored.returncode:
            steps.append(self.login.run(key, "remote/start_vendor.sh", "cameras",
                                        self.login.address, self.robot_address))
        steps += [
            self.login.sudo(key, script("take_back_system.sh", orin_host.CAMERA_RULE)),
            self.login.run(key, "remote/take_back.sh", self.launcher, orin_keys.OPERATOR)]
        failed = next((step for step in steps if step.returncode), None)
        if failed:
            return dict(label="failed", error=said(failed))
        self.trust.forget()
        print("Removed from the Orin: the payloads, the vendor's camera files, the cameras' USB rule, the adb key, "
              "people's keys and this x86's login", flush=True)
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
                print("Orin: " + ": ".join(filter(None, (result["label"], result.get("error")))), flush=True)
            cameras = {"camera_" + action: done for action, done in self.camera.items()}
            self.state = dict(self.state, **result, **cameras, checked_at=time.time(),
                              since=time.time() if changed else self.state["since"],
                              failures=0 if result["label"] in REACHED else self.state["failures"] + 1)
            annotations = {STATE_ALL: json.dumps(self.state)}
            if ssh_keys:
                annotations[orin_keys.SSH_KEYS_ANNOTATION] = json.dumps(ssh_keys)
            try:
                kube.patch_node(dict(labels={STATE: result["label"]}, annotations=annotations))
            except OSError:
                pass  # written at the next pass
            time.sleep(min(PERIOD_SECONDS * 2 ** self.state["failures"], LONGEST_SECONDS))


def main():
    if "--uplink-setup" in sys.argv:
        print(orin_host.uplink_setup(), end="")
        return
    if "--release-entry" in sys.argv:
        print(orin_release.release_entry(), end="")
        return
    profile = kube.profile(os.environ["S1U_NODE_PROFILE"])
    kube.leave_the_robots_cpus(profile)
    depth, keeper = os.environ["S1U_HEAD_DEPTH"] == "true", os.environ["S1U_HEAD_STREAM_KEEPER"] == "true"
    orin = Orin(profile, camera_timestamps.HEAD_SDK if depth else camera_timestamps.HEAD_COLOR,
                Path(__file__).with_name("uvckeep.so").read_bytes() if keeper else b"")
    print("Orin of %s at %s: payloads %s" % (os.environ["NODE_NAME"], orin.login.address, ", ".join(
        "%s %s" % (name, version) for name, (version, _) in orin.payloads.items()) or "none"), flush=True)
    threading.Thread(target=orin_cameras.watch_cameras, args=(orin,), daemon=True).start()
    threading.Thread(target=orin_vr.watch_vr, args=(orin, orin_ssh.ACCESS), daemon=True).start()
    orin.follow()


if __name__ == "__main__":
    main()
