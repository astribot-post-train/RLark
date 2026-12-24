"""The newest frames of the body's cameras, out of the vendor's ROS messages: each camera's rate, age and state, its JPEG
and the wall of the four views (cameras.py)."""
import struct
import threading
import time
from collections import deque

import cv2
import numpy

from camera_recovery import MEAN_SECONDS, SLOW_FPS, SLOW_SECONDS, VIEWS

CELL = (320, 180)
FPS_SECONDS = 5  # the rate that is reported
STALE_SECONDS = 5.0  # for the ladder, the wall and the streams: a frame this old is none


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


def state_of(frame, now, stale):
    if frame["received"] is None:
        return "absent"
    if now - frame["received"] > stale:
        return "stale"
    return "slow" if frame["slow_since"] is not None and now - frame["slow_since"] >= SLOW_SECONDS else "ok"


def decoded(jpeg, flags=cv2.IMREAD_COLOR):
    """The image of ``jpeg``, or None for one that does not decode."""
    return cv2.imdecode(numpy.frombuffer(jpeg, numpy.uint8), flags)


def encoded(image, quality):
    return cv2.imencode(".jpg", image, [cv2.IMWRITE_JPEG_QUALITY, quality])[1].tobytes()


def scaled(jpeg, scale):
    """``jpeg`` at 1/``scale`` of its size, resized after a full decode: the robot's OpenCV 4.2 ignores
    IMREAD_REDUCED_* in imdecode."""
    image = decoded(jpeg)
    size = image.shape[1] // scale, image.shape[0] // scale
    return encoded(cv2.resize(image, size, interpolation=cv2.INTER_AREA), quality=80)


def mosaic(jpegs):
    """The four views in one JPEG, black where ``jpegs`` has no view or one that does not decode."""
    canvas = numpy.zeros((2 * CELL[1], 2 * CELL[0], 3), numpy.uint8)
    for view, jpeg in jpegs.items():
        image = decoded(jpeg, cv2.IMREAD_REDUCED_COLOR_4)  # a quarter's decode where OpenCV honours it (scaled)
        if image is not None:
            index = VIEWS.index(view)
            x, y = index % 2 * CELL[0], index // 2 * CELL[1]
            canvas[y:y + CELL[1], x:x + CELL[0]] = cv2.resize(image, CELL, interpolation=cv2.INTER_AREA)
    return encoded(canvas, quality=70)


class Cameras:
    """The body's cameras' newest frames, and what each camera is."""

    def __init__(self, views, clock=time.monotonic, wall=time.time):
        self.views = tuple(view for view in VIEWS if view in views)
        self.clock = clock
        self.wall_clock = wall
        self.lock = threading.Lock()
        self.framed = threading.Condition(self.lock)
        # samples: (time, frames so far) of the last MEAN_SECONDS, one a second; slow_since: since when under SLOW_FPS.
        self.frames = {view: dict(raw=None, received=None, sequence=0, samples=deque(maxlen=MEAN_SECONDS + 1), slow_since=None)
                       for view in self.views}
        self.composed = (None, None)  # the wall as last made: (when, JPEG)

    def receive(self, view, raw):
        with self.lock:
            frame = self.frames[view]
            frame.update(raw=raw, received=self.clock(), sequence=frame["sequence"] + 1,
                         capture_ms=capture_time_ms(raw, self.wall_clock() * 1000))
            self.framed.notify_all()

    def fps(self, view, seconds=FPS_SECONDS):
        samples = self.frames[view]["samples"]
        if len(samples) < 2:
            return 0.0
        first = samples[-min(seconds + 1, len(samples))]
        return round((samples[-1][1] - first[1]) / (samples[-1][0] - first[0]), 1)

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
            return {view: state_of(frame, now, stale) for view, frame in self.frames.items()}

    def age(self, view, now):
        received = self.frames[view]["received"]
        return None if received is None else round(max(0.0, now - received), 2)

    def jpeg(self, view):
        """(the newest JPEG, its age), both None before the camera's first frame."""
        with self.lock:
            frame = self.frames[view]
            return (None if frame["raw"] is None else jpeg_of(frame["raw"])), self.age(view, self.clock())

    def live(self, view):
        """Whether ``view`` still sends; for the wall, whether any view does."""
        states = self.states(self.clock())
        return any(states[name] in ("ok", "slow") for name in (self.views if view == "wall" else (view,)))

    def next(self, view, sequence):
        """(JPEG, age, sequence, capture timestamp) of the newest frame after ``sequence``; a camera that
        stopped gives its last frame again each second, so a viewer sees its age grow, until it is not live."""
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
        jpeg = mosaic({view: jpeg_of(raw) for view, raw in fresh.items()})
        with self.lock:
            self.composed = (now, jpeg)
        return jpeg
