"""What the robot's programs leave each other on the host, under its /run/rlark: who marks the robot in use, the Run
that holds it, and the node tuner's lease for a maintenance."""
import contextlib
import json
import time
from pathlib import Path

IN_USE = Path("/in-use")  # the host's /run/rlark/in-use
MAINTENANCE = Path("/host/maintenance")  # the node tuner's lease, in the host's /run/rlark/s1u (tuner/maintenance.py)
CLAIM_FILE = Path("/host/claim")  # the Run that holds the robot, in the host's /run/rlark/s1u
DEVICE_MARK = "s1u-device"  # the device layer's (deviceImage) mark while a session is admitted or attached
# A movement that takes the robot from its Run waits this long for the device layer to release the Run's session (its
# chunk stops at the next control tick; the release stops and holds the robot and closes its capture).
RELEASE_SECONDS = 15.0


def marks():
    """Each component's mark under /run/rlark/in-use: {name: why}."""
    found = {}
    for path in sorted(IN_USE.glob("*")):
        # A component removes its mark whenever it is done, also between the listing and the read: it is gone.
        with contextlib.suppress(FileNotFoundError):
            found[path.name] = path.read_text().strip()[:200]
    return found


def maintenance():
    """The node tuner's lease as it stands now: None before the tuner's first word since the host booted, else
    {"kind": "" (no maintenance) | host | kubelet | payload, "power", "why", "held"}. A lease the tuner has not
    renewed until its "until" is over."""
    if not MAINTENANCE.exists():
        return None
    lease = json.loads(MAINTENANCE.read_text())
    return lease if lease["kind"] and time.time() < lease["until"] else dict(kind="")


def maintenance_refusal(lease):
    """Why the ``lease`` keeps the robot from what is asked of it, or ""."""
    return "maintenance: %s" % lease["why"] if lease and lease["kind"] else ""
