"""What the s1u-robot containers share: the API server with the Pod's service account, the station operator's commands
on the Node, the node profile and the log's timed lines.
Standard library only (Python 3.8: the image's /usr/bin/python3 and ROS noetic's)."""
import json
import os
import ssl
import time
from http.client import HTTPException
from urllib.request import Request, urlopen

from tuner.host_cpus import cpus  # defined there: that program is installed on the host as one file

ACCOUNT = "/var/run/secrets/kubernetes.io/serviceaccount"
OPERATOR_PREFIX = "station.rlark.io/operator-command-"
# What the camera service and the node tuner write on the Node for the repair pipeline: each a label and an annotation.
CAMERA_STATE, CAMERAS = "rlark.io/camera-state", "rlark.io/cameras"
SELF_CHECK_STATE, SELF_CHECK = "rlark.io/self-check-state", "rlark.io/self-check"


def api_server():
    """host:port of the API server as this robot's kubelet reaches it (the node tuner writes it): the cluster's
    service address answers only once kube-proxy runs again after kubelet started (a takeover), this one at once."""
    try:
        return open("/host/api-server").read().strip()
    except OSError:
        return "%s:%s" % (os.environ["KUBERNETES_SERVICE_HOST"], os.environ["KUBERNETES_SERVICE_PORT"])


def request(method, path, body=None, timeout=10):
    """The API server's open reply to ``method`` ``path``; a PATCH's ``body`` is a merge patch."""
    headers = {"Authorization": "Bearer " + open(ACCOUNT + "/token").read(),
               "Content-Type": "application/merge-patch+json" if method == "PATCH" else "application/json"}
    data = None if body is None else json.dumps(body).encode()
    sent = Request("https://%s%s" % (api_server(), path), data=data, method=method, headers=headers)
    return urlopen(sent, context=ssl.create_default_context(cafile=ACCOUNT + "/ca.crt"), timeout=timeout)


def node_metadata(timeout=10):
    """This robot's Node's metadata as the API server has it now."""
    with request("GET", "/api/v1/nodes/" + os.environ["NODE_NAME"], timeout=timeout) as reply:
        return json.load(reply)["metadata"]


def patch_node(metadata, timeout=10):
    """``metadata`` merged into this robot's Node; a resourceVersion in it makes the write conditional."""
    request("PATCH", "/api/v1/nodes/" + os.environ["NODE_NAME"], dict(metadata=metadata), timeout).close()


def watch_node(unwatched):
    """(type, metadata) of each change of this robot's Node, for ever (a watch of this one Node, as kubelet's own).
    Each watch starts with the Node as it is and ends after 30 s, so a connection cut without a word is found within
    35 s. One that fails is said (``unwatched``) and tried again after 0.5 s, then twice as long up to 5 s: right after
    a takeover the Node's network comes a few seconds after the program."""
    pause = 0.5
    while True:
        try:
            with request("GET", "/api/v1/nodes?watch=true&fieldSelector=metadata.name%%3D%s&timeoutSeconds=30"
                         % os.environ["NODE_NAME"], timeout=35) as events:
                for line in events:
                    pause = 0.5
                    event = json.loads(line)
                    yield event["type"], event["object"].get("metadata", {})
        except (OSError, ValueError, HTTPException) as error:  # IncompleteRead: the stream cut in the middle
            print("%s: %s" % (unwatched, error), flush=True)
            time.sleep(pause)
            pause = min(pause * 2, 5.0)


def operator_target(metadata):
    """Whether an operator may command the robot of this Node instance: an S1U its vendor does not hold."""
    labels = metadata.get("labels", {})
    return (not metadata.get("deletionTimestamp") and labels.get("rlark.io/robot-model") == "s1u"
            and labels.get("rlark.io/robot-holder") != "vendor")


def issued(metadata, kind):
    """The operator's ``kind`` label when it was issued for this Node instance, else ""."""
    labels, key = metadata.get("labels", {}), OPERATOR_PREFIX + kind
    return labels.get(key, "") if labels.get(key + "-uid") == metadata.get("uid") else ""


def noted(annotations, name):
    """The JSON object of the Node's annotation ``name``, empty before it was first written."""
    return json.loads(annotations.get(name, "{}"))


def say(message):
    """``message`` in the container's log with the time."""
    print("%s %s" % (time.strftime("%F %T"), message), flush=True)


def event(component, reason, message, kind="Normal"):
    """An Event on this robot's Node and its log line; one the API server does not take is only logged."""
    node = os.environ["NODE_NAME"]
    say("%s: %s" % (reason, message))
    at = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    try:
        request("POST", "/api/v1/namespaces/default/events", dict(
            metadata=dict(generateName=component + "-"), type=kind, reason=reason,
            message="%s: %s" % (node, message[:1000]),
            involvedObject=dict(kind="Node", name=node), source=dict(component=component),
            firstTimestamp=at, lastTimestamp=at, count=1)).close()
    except OSError as error:
        print("the Event is not written: %s" % error, flush=True)


def profile(path):
    """The node profile's values (KEY=VALUE lines, values possibly quoted)."""
    lines = (line.split("=", 1) for line in open(path).read().splitlines() if "=" in line and line[0] != "#")
    return {key: value.strip('"') for key, value in lines}


def leave_the_robots_cpus(profile):
    """This container off the SDK core and the device layer's CPUs, which kubelet's pool for Pods holds too: the device
    layer's VR and recording threads keep them to themselves."""
    os.sched_setaffinity(0, cpus(profile["S1U_KUBERNETES_CPUS"]))


def replace(path, text):
    """``path`` holds ``text`` from now on, written whole (readers never see half of it) and only when it differs."""
    if not os.path.exists(path) or open(path).read() != text:
        with open(path + ".new", "w") as told:
            told.write(text)
        os.replace(path + ".new", path)
