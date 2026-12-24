"""What the cameras' port serves (cameras.py lists it): the report, each view's JPEG and stream, the wall, the body's
state and the H.264 publisher's lease."""
import hmac
import json
import re
import threading
import time
import uuid
from http.server import BaseHTTPRequestHandler
from urllib.parse import parse_qs, urlparse

from camera_frames import scaled
from camera_orin import VIEWS
from camera_recovery import LINK_STOPS

BOUNDARY = "s1ucamera"
STREAMS = 16  # open streams at most
SILENT_SECONDS = 0.5  # for what is reported, and for a driver that is gone: 15 frames


def report(cameras, recovery, now, wall):
    """What GET /cameras answers and the Node's annotation holds."""
    states = cameras.states(now, SILENT_SECONDS)
    down = [view for view, state in states.items() if state in ("stale", "absent")]
    if recovery.miswired or any(view in recovery.stuck for view in down):
        overall = "stuck"
    elif down or recovery.stuck:  # a stuck camera that sends is not back before it has sent for HEALTHY_SECONDS
        overall = "recovering"
    else:
        overall = "degraded" if "slow" in states.values() or recovery.stops >= LINK_STOPS else "ok"
    return dict(state=overall, updated_at=round(wall(), 1), cameras={
        view: dict(recovery.records[view], state=states[view], fps=cameras.fps(view), age_seconds=cameras.age(view, now))
        for view in cameras.views})


class CameraHandler(BaseHTTPRequestHandler):
    """The port's requests; handler() gives it what it serves."""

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
            return self.answer_body_state()
        if url.path == "/cameras":
            return self.answer_report()
        match = re.fullmatch(r"/cameras/(%s|wall)(\.jpg|/stream)" % "|".join(VIEWS), url.path)
        if not match or match[1] not in self.cameras.views + ("wall",):
            return self.refuse(404, "Not found")
        view, kind = match.groups()
        if kind == ".jpg" and view == "wall":
            return self.answer(200, "image/jpeg", self.cameras.wall())
        if view != "wall":
            jpeg, age, _ = self.cameras.jpeg(view)
            if jpeg is None:
                return self.refuse(503, "no frame of %s yet" % view)
            if kind == ".jpg":
                return self.answer(200, "image/jpeg", jpeg, X_Age_Seconds=age)
        self.answer_stream(view, parse_qs(url.query))

    def answer_body_state(self):
        snapshot = self.body_state()
        if snapshot is None:
            return self.refuse(404, "Body state is unavailable")
        self.answer(200, "application/json", json.dumps(snapshot, allow_nan=False).encode())

    def answer_report(self):
        received_ms = self.wall() * 1000
        said = report(self.cameras, self.recovery, self.cameras.clock(), self.wall)
        # Only the HTTP report carries clock samples. The Node annotation is
        # still the state report, without per-request timestamps.
        said["clock"] = dict(received_ms=received_ms, sent_ms=self.wall() * 1000)
        self.answer(200, "application/json", json.dumps(said, ensure_ascii=False).encode())

    def answer_stream(self, view, query):
        most, usual = (10, 5) if view == "wall" else (30, 10)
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
                jpeg = scaled(jpeg, scale) if scale > 1 else jpeg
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
