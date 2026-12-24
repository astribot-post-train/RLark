"""The robot's restart the host's station-gateway asks for when the site is gone for minutes. It needs no API server."""
import json
import os
import time

import kube
import node_host
from maintenance import CEILING, LOWER_SECONDS, lease, lowered

# The host's station-gateway's (this Pod is in its PID namespace).
LINK_FILE = "/proc/1/root/var/lib/station/wg/link.json"


def asked_restart():
    """The restart the gateway asks for, or None: the tunnel is not down, or the host booted since."""
    link = node_host.read_json(LINK_FILE)
    asked = link.get("restart")
    booted = next(int(line.split()[1]) for line in open("/proc/stat") if line.startswith("btime"))
    return asked if link.get("state") == "down" and asked and asked["at"] >= booted else None


def record():
    """The file of what became of the last request this boot."""
    return f"{node_host.HOST}/link-restart.json"


def refusal(tried, held, mine):
    """Why the robot is not held for the restart now, or "": ``tried`` is what became of it, ``held`` the lease, which
    is ``mine`` when it was taken for it."""
    if tried.get("given_up"):
        return "it was given up; the gateway asks again later"
    if held.get("held") and not mine:
        return "another maintenance holds the robot"
    told = f"{node_host.HOST}/power-state"
    power = open(told).read() if os.path.exists(told) else ""
    return "the robot is in %s" % power if not mine and power in ("estop", "fault") else ""


def relink():
    """Whether a restart the gateway asks for holds the robot: lowers it, restarts it once it is down. Each request is
    tried once."""
    asked = asked_restart()
    if not asked:
        return False
    tried, held = node_host.read_json(record()), node_host.read_json(f"{node_host.HOST}/maintenance")
    if tried.get("id") != asked["id"]:
        tried = {}
    of, now = "link restart %d" % asked["id"], time.time()
    mine = held.get("of") == of
    refused = refusal(tried, held, mine)
    if refused:
        print("%s waits: %s" % (of, refused), flush=True)
        return False
    since = held["since"] if mine else now
    if now - tried.get("restarted_at", since) > LOWER_SECONDS:
        print("%s: not restarted within %d s; the lease is given up" % (of, LOWER_SECONDS), flush=True)
        kube.replace(record(), json.dumps(dict(id=asked["id"], given_up=True)))
        lease()
        return False
    lease(kind="host", of=of, power=CEILING["host"], why="restarting the robot: %s" % asked["why"], since=since,
          held=True)
    up = "" if tried else lowered("host")  # a second restart would cut into the vendor's of the Orin and the x86
    if up:
        print("%s: lowering the robot: %s" % (of, up), flush=True)
    elif not tried and node_host.host("reboot")[0] == 0:
        kube.replace(record(), json.dumps(dict(id=asked["id"], restarted_at=now)))
    return True
