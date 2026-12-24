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


def power_state():
    path = f"{node_host.HOST}/power-state"
    return open(path).read() if os.path.exists(path) else ""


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
    if tried.get("given_up"):  # the gateway asks again later
        return False
    if held.get("held") and not mine:  # another maintenance holds the robot: its restart is the one
        return False
    power = power_state()
    if not mine and power in ("estop", "fault"):
        print("%s waits: the robot is in %s" % (of, power), flush=True)
        return False
    since = held["since"] if mine else now
    if now - tried.get("restarted_at", since) > LOWER_SECONDS:
        print("%s: not restarted within %d s; the lease is given up" % (of, LOWER_SECONDS), flush=True)
        kube.replace(record(), json.dumps(dict(id=asked["id"], given_up=True)))
        lease()
        return False
    lease(kind="host", of=of, power=CEILING["host"], why="restarting the robot: %s" % asked["why"], since=since,
          held=True)
    if not tried:  # a second restart would cut into the vendor's of the Orin and the x86
        restart_once_down(asked, of, now)
    return True


def restart_once_down(asked, of, now):
    up = lowered("host")
    if up:
        print("%s: lowering the robot: %s" % (of, up), flush=True)
    elif node_host.host("reboot")[0] == 0:
        kube.replace(record(), json.dumps(dict(id=asked["id"], restarted_at=now)))
