"""The node tuner of the Addon s1u-robot, on every S1U robot x86; the whole description is astribot/docs/s1u-robot.md.
Standard library only (any image with python3, bash and nsenter). Usage: node_tuner.py [--once]

- node_profile.sh install once, then apply and status every minute, in the host's namespaces; the result on the Node:
  label rlark.io/node-profile-state = ok | drift | kubelet-restart-required, annotation rlark.io/node-profile-report;
- one maintenance at a time (maintenance.py), under the lease that lowers the robot and keeps sessions off it: the
  kubelet restart the profile needs (S1U_NODE_REBOOT idle), a restart a person asks for (restart_request.py: labels
  rlark.io/restart-request and station.rlark.io/operator-command-restart), the Orin container's switch of a payload, the
  jump of the clock.
  None waits for a Run; none begins under an emergency stop or a fault, and with S1U_NODE_POWER_OFF attended an
  operator's restart of a powered robot waits for a person. Where it stands: label rlark.io/maintenance-state,
  annotations rlark.io/maintenance and rlark.io/node-profile-restart (each restart's attempts); S1U_NODE_ROLLOUT
  paused holds every maintenance;
- the robot's restart the host's station-gateway asks for when the site is gone for minutes (link_restart.py);
- the node's conformance to the S1U specification (node_spec.py), its body, images, ssh keys and self-check
  (node_report.py), and /run/rlark/s1u/robot.json, which starts the device layer.

With S1U_NODE_WANTED removed it takes the profile back instead (node_profile.sh uninstall)."""
import functools
import hashlib
import json
import os
import re
import shutil
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from http.client import HTTPException

SOURCE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.dirname(SOURCE))  # kube.py, beside this directory
import kube  # noqa: E402
import link_restart  # noqa: E402
import node_host  # noqa: E402
import node_report  # noqa: E402
import node_spec  # noqa: E402
import restart_request  # noqa: E402
from maintenance import (OPERATOR_RESTART_STATE, REQUESTED, RESTART, Seen, advance, kubelet_restart,  # noqa: E402
                         own_maintenance)

READER = ThreadPoolExecutor(1)
# What node_profile.sh install takes from beside itself, itself included.
HOST_FILES = ("node_profile.sh", "node_status.sh", "node_facts.sh", "node_profile.env", "bodies.json", "host_cpus.py",
              "boot_report.py", "rlark-s1u-profile.service", "rlark-s1u-boot-report.service")
CATEGORY = "rlark.io/node-category"
ROBOT, BODY = "rlark.io/robot-id", "rlark.io/robot-body"
# People's keys from RLark's SSH key page (the job secret robot-ssh-keys, mounted here; none mounted: none placed).
SSH_KEYS = "/ssh-keys/authorized_keys"
KUBELET_CONFIG = "/proc/1/root/etc/kubernetes/kubelet.conf"  # the host's (this Pod is in its PID namespace)
AWAY = (OSError, HTTPException)  # the API server is not reached, or its answer was cut in the middle
# Beside the host's station-gateway's link.json, read by it: who carries out the restart it asks for.
RESTART_OWNER = os.path.join(os.path.dirname(link_restart.LINK_FILE), "restart-owner")


def keep_api_server():
    """The API server of this robot's kubelet, for every container of the robot that mounts /host (kube.api_server)."""
    kube.replace(f"{node_host.HOST}/api-server", re.search(r"server:\s*https://(\S+)", open(KUBELET_CONFIG).read())[1] + "\n")


def state(status):
    """(label value, report) from the script's status lines: kubelet-restart-required when a rule holds only after a
    restart of kubelet, drift when another fails, with those rules as the report."""
    failed = [line for line in status.splitlines() if line.startswith(("KUBELET", "DRIFT"))]
    report = "; ".join(line.split(None, 1)[1] for line in failed)
    if any(line.startswith("KUBELET") for line in failed):
        return "kubelet-restart-required", report
    return ("drift", report) if failed else ("ok", "")


def identify(labels, value):
    """Which robot this x86 is, for its device layer (the host's /run/rlark/s1u/robot.json, and roll-call.json), from the
    Node's ``labels``; not while the node profile's state ``value`` says the host's CPUs do not follow the profile yet."""
    if value == "kubelet-restart-required" or ROBOT not in labels or BODY not in labels:
        return
    # The roll call's commissioned gestures (the Addon's rollCall), before robot.json starts the device layer, which
    # reads them at its start; without them the robot has no roll call.
    roll_call = os.environ["S1U_ROLL_CALL"]
    if roll_call:
        kube.replace(f"{node_host.HOST}/roll-call.json", roll_call + "\n")
    elif os.path.exists(f"{node_host.HOST}/roll-call.json"):
        os.remove(f"{node_host.HOST}/roll-call.json")
    kube.replace(f"{node_host.HOST}/robot.json", json.dumps(dict(robot_identifier=labels[ROBOT], body=labels[BODY])) + "\n")


def follow(profile, source):
    """One pass against the API server: the state on the Node, and one step of the maintenance the robot needs."""
    value, report = state(node_host.host("status")[1])
    reading = READER.submit(node_host.host, "facts", quiet=True)  # while the robot comes down, not after it
    metadata = kube.node_metadata()
    labels, annotations = metadata.get("labels", {}), metadata.get("annotations", {})
    identify(labels, value)
    records = {key: json.loads(annotations.get(key, "{}")) for key in (RESTART, REQUESTED, OPERATOR_RESTART_STATE)}
    seen = Seen(value, report, metadata, records, *restart_request.restart_request(labels, metadata, records), profile,
                source, time.time())
    work, answer = kubelet_restart(seen), restart_request.Answer(records[seen.request_record])
    if not work:
        answer = restart_request.answer(seen)
        work = answer.work or own_maintenance(seen)
    step = advance(work, seen)
    asked = answer.record
    if step.where == "failed" and work.record == REQUESTED:
        asked = restart_request.failed(asked, work.key, step.why)
    seen = seen._replace(records=dict(records, **{seen.request_record: asked}))
    report = answer.note + report
    if work:
        detail = " (%s)" % step.why if step.why and step.why != work.why else ""
        report = "%s: %s%s; %s" % (work.why, step.where, detail, report)
    conforms, told = node_report.node_report(seen, work, step, answer.expired, node_spec.parse(reading.result()[1]))
    publish = functools.partial(node_report.publish, value, report, conforms)
    if step.attempt:
        try_restart(work, step.attempt, metadata["uid"], publish, told)
    else:
        publish(**told)


def try_restart(work, attempt, uid, publish, told):
    """The restart of ``work`` made; its ``attempt`` is on the Node before it is, as a restart of the host ends this Pod."""
    by_operator = work.record == OPERATOR_RESTART_STATE
    claimed = restart_request.operator_claim(work, uid) if by_operator else None
    if by_operator and not claimed:
        publish(**told)
        return
    publish(expected_node=claimed, **dict(told, **{work.record: json.dumps(attempt)}))
    said = node_host.host("reboot" if work.kind == "host" else "restart-kubelet")[1]
    if not by_operator:
        publish(**dict(told, **{work.record: json.dumps(dict(attempt, said=said[-300:]))}))


def watch(requested):
    """Sets ``requested`` the moment a restart is asked for on this Node (the label REQUEST; a watch of this one Node,
    started anew every 30 s). The request the Node has when this begins is the first pass's."""
    seen, first = None, True
    for _, metadata in kube.watch_node("the Node is not watched, a restart asked for is seen within a minute"):
        value = (metadata.get("labels", {}).get(restart_request.REQUEST), restart_request.operator_restart(metadata))
        if any(value) and value != seen and not first:
            requested.set()
        seen, first = value, False


def rest():
    """Nothing more to do in this container, which kubelet would start again if it ended."""
    while True:
        time.sleep(3600)


def uninstall():
    if os.path.exists(RESTART_OWNER):
        os.remove(RESTART_OWNER)  # relink no longer runs here
    code, said = node_host.host("uninstall")
    if code:
        node_report.publish("drift", said[-900:])
        raise SystemExit(code)
    node_report.publish("removed", "the host is as before the node profile from its next boot")


def install():
    code, said = node_host.host("install")
    if code:
        node_report.publish("drift", "install failed: " + said[-900:])
        raise SystemExit(code)
    with open(RESTART_OWNER, "w") as owner:
        owner.write("s1u-robot\n")


def leave_the_robots_cpus():
    """Off the SDK core and the device layer's CPUs, which kubelet's pool for Pods holds too: what this container runs
    on the host every minute stays with it. Only on a robot: another node need not have these CPUs."""
    os.sched_setaffinity(0, kube.cpus(kube.profile(f"{SOURCE}/node_profile.env")["S1U_KUBERNETES_CPUS"]))


def keep_host():
    """What needs no API server: a robot cut off from the site still follows its profile."""
    kube.replace(f"{node_host.HOST}/operator_keys", open(SSH_KEYS).read() if os.path.exists(SSH_KEYS) else "")
    node_host.host("apply")


def node_category():
    """This Node's category, waited for while the API server is away. A host this tuner installed before the outage (its
    RESTART_OWNER is there) is a robot: it follows its profile meanwhile and is restarted when its gateway asks."""
    while True:
        try:
            return kube.node_metadata().get("labels", {}).get(CATEGORY)
        except AWAY as error:
            print("the Node is not reached, again in a minute: %s" % error, flush=True)
        installed = os.environ["S1U_NODE_WANTED"] != "removed" and os.path.exists(RESTART_OWNER)
        if installed:
            leave_the_robots_cpus()
            keep_host()
        time.sleep(10 if installed and link_restart.relink() else 60)


def main():
    keep_api_server()
    for name in HOST_FILES:
        shutil.copy(f"{SOURCE}/{name}", f"{node_host.HOST}/{name}")
    category = node_category()
    if category != "robot":
        # The profile rewrites a host's CPU affinities and kubelet: only a robot's (the robot cluster's control plane
        # is a workstation, and a selector by cluster would reach it).
        print("this node is not a robot (%s): nothing is installed" % category, flush=True)
        rest()
    if os.environ["S1U_NODE_WANTED"] == "removed":
        uninstall()
        rest()
    install()
    profile = hashlib.sha256(b"".join(open(f"{SOURCE}/{name}", "rb").read() for name in (
        *HOST_FILES, "node_spec.py"))).hexdigest()[:16]
    # The Addon's timeSource: declared, the clock must be locked to it. An empty one comes as no variable at all.
    source = os.environ.get("S1U_SITE_TIME_SOURCE", "")
    leave_the_robots_cpus()
    requested = threading.Event()
    threading.Thread(target=watch, args=(requested,), daemon=True).start()
    while True:
        keep_api_server()
        if not requested.is_set():  # a restart asked for does not wait for what the next pass does as well
            keep_host()
        requested.clear()
        relinking = False
        try:
            # The restart a cut-off robot needs first: with it held, nothing of the API server's is done meanwhile.
            relinking = link_restart.relink()
            if not relinking:
                follow(profile, source)
        except AWAY as error:
            print("the Node is not reached, again in a minute: %s" % error, flush=True)
        if "--once" in sys.argv:
            return
        requested.wait(10 if relinking else 60)


if __name__ == "__main__":
    main()
