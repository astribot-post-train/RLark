"""Read-only S1U ROS1 observer: one bounded snapshot of the body's joints and endpoints (cameras.py serves it)."""

import math
import struct
import threading
import time

JOINT_TYPE = ("astribot_msgs/RobotJointState", "45165dcf13478cde61ebfe1f96d06307")
ENDPOINT_TYPE = ("astribot_msgs/RobotCartesianState", "44bea01d596ff699fa1447bec34167ac")
STALE_SECONDS = 2.0


def decode(data, dimensions):
    """The advertised fields of one message of the two pinned ROS wire types: a joint group's of ``dimensions`` joints,
    or an endpoint's (None)."""
    if len(data) > 4096:
        raise ValueError("message exceeds limit")
    _, seconds, nanos, frame_size = struct.unpack_from("<4I", data)
    if nanos >= 1_000_000_000 or frame_size > 128 or 16 + frame_size > len(data):
        raise ValueError("invalid ROS header")
    frame = data[16:16 + frame_size].decode("utf-8")
    offset = 16 + frame_size
    sample = {"sourceUnixSeconds": seconds + nanos / 1e9} if seconds or nanos else {}
    if dimensions is not None:
        return dict(sample, **joint_vectors(data, offset, dimensions))
    sample.update(endpoint_pose(data, offset))
    if frame:
        sample["frame"] = frame
    return sample


def endpoint_pose(data, offset):
    pose = struct.unpack_from("<7d", data, offset)
    if not all(map(math.isfinite, pose)) or not math.isclose(math.hypot(*pose[3:]), 1.0, abs_tol=0.01):
        raise ValueError("invalid pose")
    return dict(position=pose[:3], quaternion=pose[3:])


def joint_vectors(data, offset, dimensions):
    """The position and velocity of a joint group's ``dimensions`` joints, each where it is sent and finite."""
    if offset == len(data):
        raise ValueError("missing joint mode")
    offset += 1  # mode
    names, = struct.unpack_from("<I", data, offset)
    offset += 4
    if names not in (0, dimensions):
        raise ValueError("invalid joint name count")
    for _ in range(names):
        size, = struct.unpack_from("<I", data, offset)
        offset += 4 + size
    found = {}
    for field in ("position", "velocity"):
        count, = struct.unpack_from("<I", data, offset)
        offset += 4
        if count not in (0, dimensions):
            raise ValueError("wrong joint vector size")
        values = struct.unpack_from("<%dd" % count, data, offset)
        offset += count * 8
        if values and all(map(math.isfinite, values)):
            found[field] = values
    if not found:
        raise ValueError("no valid joint vectors")
    return found


class Latest:
    def __init__(self):
        self.samples = {}
        self.lock = threading.Lock()

    def record(self, key, sample, now):
        source = sample.get("sourceUnixSeconds")
        with self.lock:
            last_sample, arrived = self.samples.get(key, ({}, now))
            last = last_sample.get("sourceUnixSeconds")
            if source is not None and last is not None:
                # The same message again, or an older one overtaken: a clock set back is followed once it is stale.
                if source == last or (source < last and now - arrived <= STALE_SECONDS):
                    return
            self.samples[key] = sample, now

    def read(self, key, now):
        with self.lock:
            previous = self.samples.get(key)
        if previous is None:
            return {"id": key[1], "state": "waiting"}
        sample, arrived = previous
        age = max(0.0, now - arrived)
        if age > STALE_SECONDS:
            return {"id": key[1], "state": "stale", "ageSeconds": age}
        return {"id": key[1], "state": "live", "ageSeconds": age, **sample}


def subscribe(rospy, profile, body, uid):
    """Attach read-only ROS subscriptions and return a snapshot reader."""
    if profile["version"] != 1 or body not in {variant["id"] for variant in profile["variants"]}:
        raise ValueError("unsupported body profile")
    groups = {group["id"]: group["dimensions"] for group in profile["jointGroups"]}
    endpoints = profile["endpoints"]
    latest = Latest()

    def receive(raw, subscription):
        key, wire_type, size = subscription
        headers = raw._connection_header
        if (headers.get("type"), headers.get("md5sum")) != wire_type:
            rospy.logwarn_throttle(60, "S1U body observer received an unsupported ROS message type")
            return
        try:
            sample = decode(raw._buff, size)
        except (ValueError, struct.error):
            rospy.logwarn_throttle(60, "S1U body observer received an invalid ROS state sample")
            return
        latest.record(key, sample, time.monotonic())

    for key, size in groups.items():
        rospy.Subscriber("/astribot_%s/joint_space_states" % key, rospy.AnyMsg, receive,
                         (("joint", key), JOINT_TYPE, size), queue_size=1)
    for key in endpoints:
        rospy.Subscriber("/astribot_%s/endpoint_current_states" % key, rospy.AnyMsg, receive,
                         (("endpoint", key), ENDPOINT_TYPE, None), queue_size=1)

    def snapshot():
        now = time.monotonic()
        return {
            "version": profile["version"], "nodeUID": uid, "body": body,
            "joints": [latest.read(("joint", group), now) for group in groups],
            "endpoints": [latest.read(("endpoint", point), now) for point in endpoints],
        }

    return snapshot
