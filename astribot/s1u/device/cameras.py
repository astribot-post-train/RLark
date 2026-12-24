"""The robot's cameras, a container of the Addon s1u-robot (video): the one reader of the body's cameras (the
vendor's /astribot_camera/<camera>/color_compress/compressed, received raw) for whoever looks, and their keeper; the
whole description is astribot/docs/s1u-robot.md. Python 3.8.

Read-only HTTP on the node's address (S1U_NODE_ADDRESS), port PORT, which RLark's Gateway reaches through the API
server's proxy of this Pod:
    GET /cameras                       the report: state, each view's state, fps, age and place on the ladder
    GET /cameras/<view>.jpg            the newest JPEG (X-Age-Seconds)
    GET /cameras/<view>/stream?fps=N&scale=S&kbps=K    multipart JPEGs, optionally re-encoded at 1/S, capped at K kbit/s
    GET /cameras/wall.jpg, /cameras/wall/stream        the four views in one image
    GET /body-state                    the read-only body observer's snapshot (body_observer.py)
    PUT, DELETE /cameras/<view>/h264-lease/<reader>    the H.264 publisher's lease (camera_rtsp.py)

A camera is ok | slow | stale | absent. Every camera silent at once is a driver that is gone: it is started (revive).
A camera down for SETTLE_SECONDS climbs a ladder (camera_recovery.Recovery), each step an Event on the Node. The state
is on the Node: label rlark.io/camera-state ok | recovering | degraded | stuck, annotation rlark.io/cameras the report.
"""

import json
import os
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from concurrent.futures import TimeoutError as Unanswered
from http.server import ThreadingHTTPServer
from pathlib import Path

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import kube  # noqa: E402
import body_observer  # noqa: E402
from camera_driver import SERVICE, restart_camera_driver  # noqa: E402
from camera_frames import Cameras  # noqa: E402
from camera_http import SILENT_SECONDS, handler, report  # noqa: E402
from camera_orin import VENDOR  # noqa: E402
from camera_recovery import SETTLE_SECONDS, Recovery  # noqa: E402
from camera_rtsp import SourceLease  # noqa: E402
from threads import again, vital, watch_master  # noqa: E402

TOPIC = "/astribot_camera/%s/color_compress/compressed"
PORT = 18891

LOOK_SECONDS = 0.1
SUBSCRIBED_SECONDS = 3.0  # a driver that runs has sent by then
CALL_SECONDS = 30.0  # the vendor's monitor answers a call within this, or the call failed

STATE, ANNOTATION = "rlark.io/camera-state", "rlark.io/cameras"


def publish(said, published, patch):
    """``said`` (a report) written to the Node through ``patch`` when it differs from what was last written in more
    than the rates and ages; what is written now."""
    key = (said["state"], [{name: value for name, value in camera.items() if name not in ("fps", "age_seconds")}
                           for camera in said["cameras"].values()])
    if key == published:
        return published
    try:
        patch(dict(labels={STATE: said["state"]}, annotations={ANNOTATION: json.dumps(said, ensure_ascii=False)}))
    except OSError as error:
        print("the Node is not written: %s" % error, flush=True)
        return published
    print("%s cameras %s (%s)" % (time.strftime("%F %T"), said["state"], ", ".join(
        "%s %s" % (view, camera["state"]) for view, camera in said["cameras"].items())), flush=True)
    return key


def follow(cameras, recovery):
    """Every second the rates and one step of the ladder; the state on the Node the moment it changed."""
    published, ticked = None, -float("inf")
    while True:
        now = cameras.clock()
        if now - ticked >= 1.0:
            cameras.sample(now)
            recovery.tick(now)
            ticked = now
        published = publish(report(cameras, recovery, now, time.time), published, kube.patch_node)
        time.sleep(LOOK_SECONDS)


def revive(cameras, start, event, restarted_at):
    """The camera driver started the moment every camera is silent, once for each time they go. Not in the blank of
    the ladder's own restart (``restarted_at``): a start sent into a driver that is starting kept it from sending."""
    asked = False
    time.sleep(SUBSCRIBED_SECONDS)
    while True:
        states = cameras.states(cameras.clock(), SILENT_SECONDS)
        if not all(state in ("stale", "absent") for state in states.values()):
            asked = False
        elif cameras.clock() - restarted_at() < SETTLE_SECONDS:
            asked = True
        elif not asked:
            try:
                start()
                asked = True
                event("CameraDriverStart", "every camera is silent: the camera driver asked to start", "Normal")
            except Exception as error:  # the vendor's monitor is away (a boot) or refused: asked again
                print("the camera driver is not started: %s" % error, flush=True)
                time.sleep(1.0)
        time.sleep(LOOK_SECONDS)


def answered(call, value):
    """``call(value)`` on a thread of its own: one that hangs does not stop the ladder."""
    caller = ThreadPoolExecutor(1)
    try:
        return caller.submit(call, value).result(CALL_SECONDS)
    except Unanswered:
        raise RuntimeError("no answer in %d s" % CALL_SECONDS) from None
    finally:
        caller.shutdown(wait=False)


def source_lease(cameras, node, source_key):
    """The H.264 publisher's lease, or None where the publisher is not configured or its path is not this robot's."""
    target = os.environ.get("S1U_CAMERA_RTSP_PREFIX", "")
    user, password = os.environ.get("S1U_CAMERA_RTSP_USER", ""), os.environ.get("S1U_CAMERA_RTSP_PASSWORD", "")
    if not target:
        return None
    if len(source_key.encode()) < 32 or not user or not password:
        print("Camera H.264 publisher disabled: source key or RTSP credentials are not configured", flush=True)
        return None
    try:
        return SourceLease(cameras.jpeg, target, node, user, password)
    except ValueError:
        print("Camera H.264 publisher disabled: invalid RTSP path", flush=True)
        return None


def main():
    profile = kube.profile(os.environ["S1U_NODE_PROFILE"])
    # On the device layer's CPUs, off the SDK command thread's core.
    os.sched_setaffinity(0, kube.cpus(profile["S1U_DEVICE_CPUS"]) - kube.cpus(profile["S1U_SDK_CPUS"]))
    os.environ.update(ROS_MASTER_URI="http://%s:11311" % profile["S1U_ROS_IP_ADDRESS"], ROS_IP=profile["S1U_ROS_IP_ADDRESS"])
    import rospy
    from std_srvs.srv import SetBool

    node, address = os.environ["NODE_NAME"], os.environ["S1U_NODE_ADDRESS"]
    metadata = kube.node_metadata()
    body = metadata["labels"]["rlark.io/robot-body"]
    cameras = Cameras(json.loads(Path(os.environ["S1U_BODIES"]).read_text())[body])

    def call(value):
        rospy.wait_for_service(SERVICE, timeout=5.0)
        reply = answered(rospy.ServiceProxy(SERVICE, SetBool), value)
        return reply.success, reply.message

    def event(reason, message, kind):
        kube.event("s1u-cameras", reason, message, kind)

    body_state = []  # the body observer's snapshot reader, once ROS is there
    recovery = Recovery(cameras, lambda: restart_camera_driver(call), os.environ["S1U_CAMERA_DIRECTORY"], event)
    # The port first: with the robot's master down the cameras are absent, the service is not missing.
    source_key = os.environ.get("S1U_CAMERA_SOURCE_KEY", "")
    server = ThreadingHTTPServer((address, PORT), handler(
        cameras, recovery, body_state=lambda: body_state[0]() if body_state else None,
        source_lease=source_lease(cameras, node, source_key), source_key=source_key))
    server.daemon_threads = True
    threading.Thread(target=server.serve_forever, daemon=True).start()
    vital(follow, cameras, recovery)
    again(watch_master, os.environ["ROS_MASTER_URI"], "/s1u_cameras")
    print("Cameras of %s (%s, %s) on %s:%d" % (node, body, ", ".join(cameras.views), address, PORT), flush=True)
    rospy.init_node("s1u_cameras", disable_signals=True)  # waits for the master
    for view in cameras.views:
        rospy.Subscriber(TOPIC % VENDOR[view], rospy.AnyMsg, lambda message, view=view: cameras.receive(view, message._buff),
                         queue_size=1, buff_size=16 * 1024 * 1024)
    vital(revive, cameras, lambda: restart_camera_driver(call, stop=False), event, lambda: recovery.restarted_at)
    try:
        capabilities = json.loads(Path("/s1u/device/capabilities.json").read_text())
        body_state.append(body_observer.subscribe(rospy, capabilities, body, metadata["uid"]))
    except (OSError, ValueError, KeyError) as error:
        print("Read-only body state unavailable: %s" % error, flush=True)
    threading.Event().wait()


if __name__ == "__main__":
    main()
