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

import hmac
import json
import os
import re
import struct
import sys
import threading
import time
import uuid
from collections import deque
from concurrent.futures import ThreadPoolExecutor
from concurrent.futures import TimeoutError as Unanswered
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

import cv2
import numpy

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import kube  # noqa: E402
import body_observer  # noqa: E402
from camera_recovery import (  # noqa: E402
    ALL_SILENT, ANSWER_SECONDS, GRACE_SECONDS, HEALTHY_SECONDS, NO_DEVICE, NO_SERVICE, NO_SERVICE_SECONDS,
    RESET_FAILED, RESTARTS, RESTART_SECONDS, SETTLE_SECONDS, SLOW_FPS, SLOW_RESTART_SECONDS, SLOW_SECONDS,
    STUCK, STUCK_RETRY_SECONDS, SUSPECT, TOGETHER_SECONDS, VENDOR, VIEWS, Recovery,
)
from camera_rtsp import SourceLease  # noqa: E402
from power import restart_camera_driver  # noqa: E402
from threads import again, vital, watch_master  # noqa: E402

TOPIC = "/astribot_camera/%s/color_compress/compressed"
SERVICE = "/astribot_system_monitor/camera_control_command"
PORT = 18891
BOUNDARY = "s1ucamera"
CELL = (128, 72)
STREAMS = 16  # open streams at most

STALE_SECONDS = 5.0  # for the ladder and the wall: a frame this old is none
SILENT_SECONDS = 0.5  # for what is reported, and for a driver that is gone: 15 frames
LOOK_SECONDS = 0.1
SUBSCRIBED_SECONDS = 3.0  # a driver that runs has sent by then
CALL_SECONDS = 30.0  # the vendor's monitor answers a call within this, or the call failed

STATE, ANNOTATION = "rlark.io/camera-state", "rlark.io/cameras"


def jpeg_of(raw):
    """The JPEG in a serialized sensor_msgs/CompressedImage: after the header (seq, stamp, frame_id) and the format."""
    (length,) = struct.unpack_from("<I", raw, 12)
    offset = 16 + length
    (length,) = struct.unpack_from("<I", raw, offset)
    offset += 4 + length
    (length,) = struct.unpack_from("<I", raw, offset)
    return raw[offset + 4:offset + 4 + length]


def capture_time_ms(raw, received_ms):
    """ROS header.stamp in Unix milliseconds, only when plausible on the robot clock."""
    seconds, nanos = struct.unpack_from("<2I", raw, 4)
    if not seconds or nanos >= 1_000_000_000:
        return None
    stamp = seconds * 1000 + nanos / 1_000_000
    return stamp if -50 <= received_ms - stamp <= 5000 else None


class Cameras:
    """The body's cameras' newest frames, and what each camera is."""

    def __init__(self, views, clock=time.monotonic, wall=time.time):
        self.views = tuple(view for view in VIEWS if view in views)
        self.clock = clock
        self.wall_clock = wall
        self.lock = threading.Lock()
        self.framed = threading.Condition(self.lock)
        # samples: (time, frames so far) of the last five seconds, one a second; slow_since: since when under SLOW_FPS.
        self.frames = {view: dict(raw=None, received=None, sequence=0, samples=deque(maxlen=6), slow_since=None)
                       for view in self.views}
        self.composed = (None, None)  # the wall as last made: (when, JPEG)

    def receive(self, view, raw):
        with self.lock:
            frame = self.frames[view]
            frame.update(raw=raw, received=self.clock(), sequence=frame["sequence"] + 1,
                         capture_ms=capture_time_ms(raw, self.wall_clock() * 1000))
            self.framed.notify_all()

    def fps(self, view):
        samples = self.frames[view]["samples"]
        if len(samples) < 2:
            return 0.0
        return round((samples[-1][1] - samples[0][1]) / (samples[-1][0] - samples[0][0]), 1)

    def sample(self, now):
        """Once a second: each camera's rate over the last five, and since when a camera that sends is under SLOW_FPS
        (one that sends nothing is stale, not slow: after it is back it has SLOW_SECONDS to reach its rate)."""
        with self.lock:
            for view, frame in self.frames.items():
                frame["samples"].append((now, frame["sequence"]))
                sending = frame["received"] is not None and now - frame["received"] <= STALE_SECONDS
                frame["slow_since"] = (frame["slow_since"] or now) if sending and self.fps(view) < SLOW_FPS else None

    def states(self, now, stale=STALE_SECONDS):
        with self.lock:
            return {view: "absent" if frame["received"] is None else
                    "stale" if now - frame["received"] > stale else
                    "slow" if frame["slow_since"] is not None and now - frame["slow_since"] >= SLOW_SECONDS else "ok"
                    for view, frame in self.frames.items()}

    def age(self, view, now):
        received = self.frames[view]["received"]
        return None if received is None else round(max(0.0, now - received), 2)

    def jpeg(self, view):
        """(the newest JPEG, its age, its sequence), JPEG and age None before the camera's first frame."""
        with self.lock:
            frame = self.frames[view]
            return (None if frame["raw"] is None else jpeg_of(frame["raw"])), self.age(view, self.clock()), frame["sequence"]

    def next(self, view, sequence):
        """(JPEG, age, sequence, capture timestamp) of the newest frame after ``sequence``; a camera that
        stopped gives its last frame again each second, so a viewer sees its age grow."""
        with self.lock:
            frame = self.frames[view]
            self.framed.wait_for(lambda: frame["sequence"] != sequence, timeout=1)
            return jpeg_of(frame["raw"]), self.age(view, self.clock()), frame["sequence"], frame["capture_ms"]

    def wall(self):
        """The four views as one JPEG, made at most ten times a second however many ask; a view without a fresh
        frame (or whose frame does not decode) black."""
        now = self.clock()
        with self.lock:
            if self.composed[0] is not None and now - self.composed[0] < 0.1:
                return self.composed[1]
            fresh = {view: frame["raw"] for view, frame in self.frames.items()
                     if frame["received"] is not None and now - frame["received"] <= STALE_SECONDS}
        canvas = numpy.zeros((2 * CELL[1], 2 * CELL[0], 3), numpy.uint8)
        for index, view in enumerate(VIEWS):
            image = cv2.imdecode(numpy.frombuffer(jpeg_of(fresh[view]), numpy.uint8), cv2.IMREAD_REDUCED_COLOR_4) if view in fresh else None
            if image is not None:
                x, y = index % 2 * CELL[0], index // 2 * CELL[1]
                canvas[y:y + CELL[1], x:x + CELL[0]] = cv2.resize(image, CELL, interpolation=cv2.INTER_AREA)
        jpeg = cv2.imencode(".jpg", canvas, [cv2.IMWRITE_JPEG_QUALITY, 70])[1].tobytes()
        with self.lock:
            self.composed = (now, jpeg)
        return jpeg


def report(cameras, recovery, now, wall):
    """What GET /cameras answers and the Node's annotation holds."""
    states = cameras.states(now, SILENT_SECONDS)
    down = [view for view, state in states.items() if state in ("stale", "absent")]
    overall = ("stuck" if any(view in recovery.stuck for view in down) else "recovering" if down else
               "degraded" if "slow" in states.values() else "ok")
    return dict(state=overall, updated_at=round(wall(), 1), cameras={
        view: dict(recovery.records[view], state=states[view], fps=cameras.fps(view), age_seconds=cameras.age(view, now))
        for view in cameras.views})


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


class CameraHandler(BaseHTTPRequestHandler):
    def setup(self):
        super().setup()
        self.connection.settimeout(10)  # a viewer that stopped reading is let go

    def log_message(self, *arguments):
        pass

    def do_PUT(self):
        self.change_source_lease()

    def do_DELETE(self):
        self.change_source_lease()

    def change_source_lease(self):
        match = re.fullmatch(r"/cameras/([a-z_]+)/h264-lease/([a-f0-9-]{36})", self.path)
        if self.source_lease is None or not match or match[1] not in self.cameras.views:
            return self.refuse(404, "Not found")
        supplied = self.headers.get("X-RLark-Camera-Source-Key", "").encode()
        if not self.source_key or not hmac.compare_digest(supplied, self.source_key.encode()):
            return self.refuse(403, "Forbidden")
        if self.headers.get("Transfer-Encoding") or self.headers.get("Content-Length", "0") != "0":
            return self.refuse(400, "Unexpected request body")
        view, raw_id = match.groups()
        try:
            reader = str(uuid.UUID(raw_id))
        except ValueError:
            return self.refuse(400, "Invalid reader lease")
        if self.headers.get("X-RLark-Camera-Source-Path") != self.source_lease.path + "/" + view:
            return self.refuse(409, "Publisher path does not match this robot")
        if self.command == "DELETE":
            self.source_lease.release(view, reader)
        elif not self.source_lease.renew(view, reader):
            return self.refuse(409, "A different camera publisher is active or stopping")
        self.answer(204, "text/plain", b"")

    def answer(self, status, kind, body, **headers):
        self.send_response(status)
        self.send_header("Content-Type", kind)
        self.send_header("Cache-Control", "no-store")
        self.send_header("Content-Length", str(len(body)))
        for name, value in headers.items():
            self.send_header(name.replace("_", "-"), str(value))
        self.end_headers()
        self.wfile.write(body)

    def refuse(self, status, detail):
        self.answer(status, "application/json", json.dumps(dict(detail=detail)).encode())

    def do_GET(self):
        url = urlparse(self.path)
        if url.path == "/body-state":
            snapshot = self.body_state()
            if snapshot is None:
                return self.refuse(404, "Body state is unavailable")
            return self.answer(200, "application/json", json.dumps(snapshot, allow_nan=False).encode())
        if url.path == "/cameras":
            received_ms = self.wall() * 1000
            said = report(self.cameras, self.recovery, self.cameras.clock(), self.wall)
            # Only the HTTP report carries clock samples. The Node annotation is
            # still the state report, without per-request timestamps.
            said["clock"] = dict(received_ms=received_ms, sent_ms=self.wall() * 1000)
            return self.answer(200, "application/json", json.dumps(said, ensure_ascii=False).encode())
        match = re.fullmatch(r"/cameras/(%s|wall)(\.jpg|/stream)" % "|".join(VIEWS), url.path)
        if not match or match[1] not in self.cameras.views + ("wall",):
            return self.refuse(404, "Not found")
        view = match[1]
        if match[2] == ".jpg" and view == "wall":
            return self.answer(200, "image/jpeg", self.cameras.wall())
        if view != "wall":
            jpeg, age, _ = self.cameras.jpeg(view)
            if jpeg is None:
                return self.refuse(503, "no frame of %s yet" % view)
            if match[2] == ".jpg":
                return self.answer(200, "image/jpeg", jpeg, X_Age_Seconds=age)
        most, usual = (10, 5) if view == "wall" else (30, 10)
        query = parse_qs(url.query)
        rate = query.get("fps", [str(usual)])[0]
        scale, kbps = query.get("scale", ["1"])[0], query.get("kbps", ["0"])[0]
        if not rate.isdigit() or not 1 <= int(rate) <= most:
            return self.refuse(400, "fps is 1 to %d" % most)
        if scale not in ("1", "2", "4", "8") or not kbps.isdigit():
            return self.refuse(400, "scale is 1, 2, 4 or 8 and kbps a whole number")
        if not self.open_streams.acquire(blocking=False):
            return self.refuse(503, "%d streams are open already" % STREAMS)
        try:
            self.stream(view, int(rate), int(scale), int(kbps))
        except OSError:
            pass  # the viewer left
        finally:
            self.open_streams.release()

    def stream(self, view, rate, scale, kbps):
        self.send_response(200)
        self.send_header("Content-Type", "multipart/x-mixed-replace; boundary=" + BOUNDARY)
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Accel-Buffering", "no")  # the console's nginx passes each part on as it comes
        self.end_headers()
        sequence = None
        while True:
            began = time.monotonic()
            if view == "wall":
                jpeg, aged = self.cameras.wall(), ""
            else:
                jpeg, age, sequence, captured = self.cameras.next(view, sequence)
                if scale > 1:
                    # Resized after a full decode: the robot's OpenCV 4.2 ignores IMREAD_REDUCED_* in imdecode.
                    image = cv2.imdecode(numpy.frombuffer(jpeg, numpy.uint8), cv2.IMREAD_COLOR)
                    image = cv2.resize(image, (image.shape[1] // scale, image.shape[0] // scale),
                                       interpolation=cv2.INTER_AREA)
                    jpeg = cv2.imencode(".jpg", image, [cv2.IMWRITE_JPEG_QUALITY, 80])[1].tobytes()
                aged = "X-Age-Seconds: %s\r\n" % age
                if captured is not None:
                    aged += "X-Camera-Capture-Ms: %.3f\r\n" % captured
            self.wfile.write(("--%s\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n%s\r\n"
                              % (BOUNDARY, len(jpeg), aged)).encode() + jpeg + b"\r\n")
            self.wfile.flush()
            # A frame takes 1/rate, or as long as the kbps cap needs to send it.
            spacing = max(1 / rate, 8 * len(jpeg) / (1000 * kbps) if kbps else 0)
            time.sleep(max(0.0, spacing - (time.monotonic() - began)))


def handler(cameras, recovery, wall=time.time, body_state=lambda: None, source_lease=None, source_key=""):
    return type("Handler", (CameraHandler,), dict(
        cameras=cameras, recovery=recovery, wall=staticmethod(wall), body_state=staticmethod(body_state),
        source_lease=source_lease, source_key=source_key, open_streams=threading.Semaphore(STREAMS)))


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


def revive(cameras, start, event, restarted_at=lambda: -float("inf")):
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


def main():
    profile = kube.profile(os.environ["S1U_NODE_PROFILE"])
    # On the device layer's CPUs, off the SDK command thread's core.
    os.sched_setaffinity(0, kube.cpus(profile["S1U_DEVICE_CPUS"]) - kube.cpus(profile["S1U_SDK_CPUS"]))
    os.environ.update(ROS_MASTER_URI="http://%s:11311" % profile["S1U_ROS_IP_ADDRESS"], ROS_IP=profile["S1U_ROS_IP_ADDRESS"])
    import rospy
    from std_srvs.srv import SetBool

    node = os.environ["NODE_NAME"]
    metadata = kube.node_metadata()
    body = metadata["labels"]["rlark.io/robot-body"]
    cameras = Cameras(json.loads(Path(os.environ["S1U_BODIES"]).read_text())[body])

    def call(value):
        """The vendor's service called on a thread of its own: one that hangs does not stop the ladder."""
        rospy.wait_for_service(SERVICE, timeout=5.0)
        caller = ThreadPoolExecutor(1)
        try:
            reply = caller.submit(rospy.ServiceProxy(SERVICE, SetBool), value).result(CALL_SECONDS)
        except Unanswered:
            raise RuntimeError("no answer in %d s" % CALL_SECONDS) from None
        finally:
            caller.shutdown(wait=False)
        return reply.success, reply.message

    def event(reason, message, kind):
        kube.event("s1u-cameras", reason, message, kind)

    recovery = Recovery(cameras, lambda: restart_camera_driver(call), os.environ["S1U_CAMERA_DIRECTORY"], event)
    # The port first: with the robot's master down the cameras are absent, the service is not missing.
    observer = None
    rtsp_target = os.environ.get("S1U_CAMERA_RTSP_PREFIX", "")
    source_key = os.environ.get("S1U_CAMERA_SOURCE_KEY", "")
    rtsp_user = os.environ.get("S1U_CAMERA_RTSP_USER", "")
    rtsp_password = os.environ.get("S1U_CAMERA_RTSP_PASSWORD", "")
    source_lease = None
    if rtsp_target and len(source_key.encode()) >= 32 and rtsp_user and rtsp_password:
        try:
            source_lease = SourceLease(cameras.jpeg, rtsp_target, node, username=rtsp_user, password=rtsp_password)
        except ValueError:
            print("Camera H.264 publisher disabled: invalid RTSP path", flush=True)
    elif rtsp_target:
        print("Camera H.264 publisher disabled: source key or RTSP credentials are not configured", flush=True)
    server = ThreadingHTTPServer((os.environ["S1U_NODE_ADDRESS"], PORT),
                                 handler(cameras, recovery, body_state=lambda: observer() if observer else None,
                                         source_lease=source_lease, source_key=source_key))
    server.daemon_threads = True
    threading.Thread(target=server.serve_forever, daemon=True).start()
    vital(follow, cameras, recovery)
    again(watch_master, os.environ["ROS_MASTER_URI"], "/s1u_cameras")
    print("Cameras of %s (%s, %s) on %s:%d" % (node, body, ", ".join(cameras.views), os.environ["S1U_NODE_ADDRESS"], PORT), flush=True)
    rospy.init_node("s1u_cameras", disable_signals=True)  # waits for the master
    for view in cameras.views:
        rospy.Subscriber(TOPIC % VENDOR[view], rospy.AnyMsg, lambda message, view=view: cameras.receive(view, message._buff),
                         queue_size=1, buff_size=16 * 1024 * 1024)
    vital(revive, cameras, lambda: restart_camera_driver(call, stop=False), event, lambda: recovery.restarted_at)
    try:
        capabilities = json.loads(Path("/s1u/device/capabilities.json").read_text())
        observer = body_observer.subscribe(rospy, capabilities, body, metadata["uid"])
    except (OSError, ValueError, KeyError) as error:
        print("Read-only body state unavailable: %s" % error, flush=True)
    threading.Event().wait()


if __name__ == "__main__":
    main()
