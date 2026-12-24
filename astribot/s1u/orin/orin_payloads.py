"""What the Orin switches to only under the robot's maintenance (orin.py): the Addon's payloads as ~/rl/NAME.<version>,
the MAXN power mode, the camera files (camera_timestamps.py). The node tuner says when, in /run/rlark/s1u/rollout."""
import hashlib
import io
import tarfile
from pathlib import Path

import camera_timestamps
from camera_switch import camera_switching
from orin_ssh import script

HOST = "/host"  # the host's /run/rlark/s1u, the node tuner's word
DECLARED = "cat ~/rl/.rlark-payloads 2>/dev/null | xargs"  # prints the payloads last declared there
LOG_CHARACTERS = 200  # of each line of a payload's journal
RESTARTED_SECONDS = 300  # a payload's service that restarted itself this recently is down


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


def place(orin, key, power_mode, camera_timestamps):
    """The MAXN power mode and the camera files, where the Orin's facts read otherwise, and the declared payloads at
    their versions, those no longer declared removed: (the steps taken, what waits for the robot's maintenance or None,
    each payload's state)."""
    told = Path(HOST + "/rollout")
    allowed = told.exists() and told.read_text().startswith("allowed")
    questions = {name: "cat ~/rl/%s/VERSION 2>/dev/null" % name for name in orin.payloads}
    on = orin.login.read(key, dict(declared=DECLARED, **questions))
    steps, waiting = [], []
    if power_mode != "0000" and allowed:
        steps.append(set_power_mode(orin.login, key, power_mode))
    elif power_mode != "0000":
        waiting.append("the MAXN power mode starts with the robot's maintenance")
    if camera_timestamps == "vendor" and allowed:
        steps.append(patch_cameras(orin, key))
    elif camera_timestamps == "vendor":
        waiting.append("the camera timestamps start with the robot's maintenance")
    states = {}
    for name, (version, _) in orin.payloads.items():
        switched, running, waits = switch(orin, key, name, on[name] or "none", allowed)
        steps += switched
        states[name] = dict(wanted=version, running=running)
        if waits:
            waiting.append("%s %s is on the Orin; it starts with the robot's maintenance" % (name, version))
    steps += declare(orin, key, on["declared"].split())
    steps += check(orin.login, key, states)
    return steps, "; ".join(waiting) or None, states


def declare(orin, key, declared):
    """The payloads on the Orin that are no longer ``declared`` dropped, and the list of those that are kept there."""
    steps = []
    for name in set(declared) - set(orin.payloads):
        steps += drop(orin.login, key, name)
        print("Payload %s removed from the Orin: no longer declared" % name, flush=True)
    listed = "mkdir -p ~/rl && echo %s > ~/rl/.rlark-payloads" % " ".join(sorted(orin.payloads))
    return [*steps, orin.login.ssh(key, listed)]


def check(login, key, states):
    """The health of each payload that runs its declared version, into its state."""
    current = sorted(name for name, versions in states.items() if versions["running"] == versions["wanted"])
    if not current:
        return []
    step = login.sudo(key, script("payload_status.sh", login.user, *current))
    for name, health in parse_health(step.stdout.decode(errors="replace")).items():
        states[name]["health"] = health
    return [step]


def down(payloads):
    """Each payload whose service is not active, or is and restarted itself lately, in a line."""
    lines = []
    for name, versions in payloads.items():
        health = versions.get("health")
        if not health:  # not on its declared version yet
            continue
        restarted = health["restarts"] and health["age"] < RESTARTED_SECONDS
        if health["active"] != "active" or restarted:
            lines.append("%s: %s (%s), %d automatic restarts, %d s in this state" % (
                name, health["active"], health["sub"], health["restarts"], health["age"]))
    return lines


def set_power_mode(login, key, mode):
    """Mode 0, MAXN on the AGX Orin, which nvpmodel keeps from then on: the cameras' decode and JPEG encode run on the
    Orin's CPUs, and a lower mode (fewer, slower cores) delays every image. Leaving a mode with another memory clock
    takes a reboot, which --force does."""
    step = login.sudo(key, "nvpmodel -m 0 --force")
    print("The Orin's power mode set to MAXN (was %s)" % mode, flush=True)
    return step


def patch_cameras(orin, key):
    with camera_switching():
        if orin.uvckeep:  # never written over the library the running driver has mapped: apply replaces that one
            orin.login.upload(key, "~/rl/.uvckeep.so", orin.uvckeep)
        step = orin.login.run(key, "camera_timestamps.py", "apply", orin.head, *(["uvckeep"] if orin.uvckeep else []))
    print("The camera library patched, the head on %s and the wrists at %s; the camera container starts the driver" % (
        orin.head, camera_timestamps.WRIST), flush=True)
    return step


def switch(orin, key, name, running, allowed):
    """The declared version of ``name`` installed on the Orin beside the ``running`` one, and switched to where
    ``allowed``: (the steps taken, the version running now, whether the switch waits). One that does not unpack or
    install leaves the version before in place and running."""
    version, archive = orin.payloads[name]
    if running == version:
        return [], version, False
    directory = "~/rl/%s.%s" % (name, version)
    placed = orin.login.ssh(key, "rm -rf {0} && mkdir -p {0} && tar -xz -C {0}".format(directory), archive)
    if placed.returncode:
        return [placed], running, False
    installed = orin.login.sudo(key, "%s/install" % directory)
    if installed.returncode or not allowed:
        return [placed, installed], running, not installed.returncode
    linked = orin.login.run(key, "remote/switch_payload.sh", name, version)
    started = orin.login.sudo(key, "%s/install restart" % directory)
    print("Payload %s %s started on the Orin (was %s)" % (name, version, running), flush=True)
    return [placed, installed, linked, started], version, False


def parse_health(said):
    """{payload: its install script's status} of what remote/payload_status.sh prints."""
    states = {}
    for line in said.splitlines():
        field, _, value = line.partition("=")
        if field == "payload":
            states[value] = health = dict(log=[])
        elif field == "log":
            health["log"].append(value[:LOG_CHARACTERS])
        else:
            health[field] = int(value) if field in ("restarts", "age") else value
    return states


def drop(login, key, name):
    """The steps that take a payload off the Orin: its own removal, then its files."""
    install = "~%s/rl/%s/install" % (login.user, name)
    return [login.sudo(key, "sh -c '[ ! -x {0} ] || {0} remove'".format(install)),
            login.ssh(key, "cd ~/rl && rm -rf {0} {0}.????????????????".format(name))]
