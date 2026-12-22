"""What the Orin switches to only under the robot's maintenance (orin.py): the Addon's payloads as ~/rl/NAME.<version>, the
MAXN power mode, the camera files (camera_timestamps.py). The node tuner says when, in /run/rlark/s1u/rollout."""
import fcntl
import hashlib
import io
import tarfile
from pathlib import Path

import camera_timestamps

HOST = "/host"  # the host's /run/rlark/s1u, the node tuner's word
# The camera driver's stop and start one at a time across the Pod's containers (camera_driver.CAMERA_SWITCH): the
# video container's revival waits instead of starting the driver while the head is still away.
CAMERA_SWITCH = "/camera/driver-switch.lock"
LOG_CHARACTERS = 200  # of each line of a payload's journal
# A payload whose service a robot's return removed (its files kept) is installed and started again; each one's status.
STATUS = ("sh -c 'for name in %s; do i=~%s/rl/$name/install; ! $i status | grep -qx active=inactive "
          "|| { $i && $i restart; }; echo payload=$name; $i status; done'")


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


def place(orin, key, steps, result):
    """The MAXN power mode, the camera files and the declared payloads at their versions, those no longer declared
    removed; the steps taken onto ``steps``, the payloads' state into ``result``. What waits, or ""."""
    told = Path(HOST + "/rollout")
    allowed = told.exists() and told.read_text().startswith("allowed")
    questions = {name: "cat ~/rl/%s/VERSION 2>/dev/null" % name for name in orin.payloads}
    on = orin.read(key, dict(declared="cat ~/rl/.rlark-payloads 2>/dev/null | xargs", **questions))
    waiting = []
    if result["power_mode"] != "0000":
        if allowed:
            steps.append(set_power_mode(orin, key, result["power_mode"]))
        else:
            waiting.append("the MAXN power mode starts with the robot's maintenance")
    if result["camera_timestamps"] == "vendor":
        if allowed:
            steps.append(patch_cameras(orin, key))
        else:
            waiting.append("the camera timestamps start with the robot's maintenance")
    states = {}
    for name, (version, _) in orin.payloads.items():
        running, waits = switch(orin, key, steps, name, on[name] or "none", allowed)
        states[name] = dict(wanted=version, running=running)
        if waits:
            waiting.append("%s %s is on the Orin; it starts with the robot's maintenance" % (name, version))
    for name in set(on["declared"].split()) - set(orin.payloads):
        steps += drop(orin, key, name)
        print("Payload %s removed from the Orin: no longer declared" % name, flush=True)
    steps.append(orin.ssh(key, "mkdir -p ~/rl && echo %s > ~/rl/.rlark-payloads" % " ".join(sorted(orin.payloads))))
    current = sorted(name for name, versions in states.items() if versions["running"] == versions["wanted"])
    if current:
        steps.append(orin.sudo(key, STATUS % (" ".join(current), orin.user)))
        for name, health in parse_health(steps[-1].stdout.decode(errors="replace")).items():
            states[name]["health"] = health
    result["payloads"] = states
    return "; ".join(waiting)


def set_power_mode(orin, key, mode):
    """Mode 0, MAXN on the AGX Orin, which nvpmodel keeps from then on: the cameras' decode and JPEG encode run on the
    Orin's CPUs, and a lower mode (fewer, slower cores) delays every image. Leaving a mode with another memory clock
    takes a reboot, which --force does."""
    step = orin.sudo(key, "nvpmodel -m 0 --force")
    print("The Orin's power mode set to MAXN (was %s)" % mode, flush=True)
    return step


def patch_cameras(orin, key):
    with open(CAMERA_SWITCH, "w") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if orin.uvckeep:  # never written over the library the running driver has mapped: apply replaces that one
            orin.upload(key, "~/rl/.uvckeep.so", orin.uvckeep)
        step = orin.run(key, "camera_timestamps.py", "apply", orin.head, *(["uvckeep"] if orin.uvckeep else []))
    print("The camera library patched, the head on %s and the wrists at %s; the camera container starts the driver" % (
        orin.head, camera_timestamps.WRIST), flush=True)
    return step


def switch(orin, key, steps, name, running, allowed):
    """The declared version of ``name`` installed on the Orin beside the ``running`` one, and switched to where
    ``allowed``: (the version running now, whether the switch waits). One that does not unpack or install leaves the
    version before in place and running."""
    version, archive = orin.payloads[name]
    if running == version:
        return version, False
    directory = "~/rl/%s.%s" % (name, version)
    steps.append(orin.ssh(key, "rm -rf {0} && mkdir -p {0} && tar -xz -C {0}".format(directory), archive))
    if not steps[-1].returncode:
        steps.append(orin.sudo(key, "%s/install" % directory))
    if steps[-1].returncode:
        return running, False
    if not allowed:
        return running, True
    # A directory there before the versions is kept aside; older versions go.
    steps.append(orin.ssh(key, (
        "cd ~/rl && {{ [ -L {1} ] || [ ! -e {1} ] || mv {1} {1}.before_{0}; }} && ln -sfn {1}.{0} {1} "
        "&& ls -d {1}.* | grep -v -e '{0}$' -e before_ | xargs -r rm -rf").format(version, name)))
    steps.append(orin.sudo(key, "%s/install restart" % directory))
    print("Payload %s %s started on the Orin (was %s)" % (name, version, running), flush=True)
    return version, False


def parse_health(said):
    """{payload: its install script's status} of STATUS's output: a "payload=NAME" line, then that payload's fields."""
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


def drop(orin, key, name):
    """The steps that take a payload off the Orin: its own removal, then its files."""
    install = "~%s/rl/%s/install" % (orin.user, name)
    return [orin.sudo(key, "sh -c '[ ! -x {0} ] || {0} remove'".format(install)),
            orin.ssh(key, "cd ~/rl && rm -rf {0} {0}.????????????????".format(name))]
