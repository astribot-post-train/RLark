"""Where each camera is on the recovery ladder (camera_recovery.py), and what is said of it."""
import time
from collections import defaultdict
from dataclasses import dataclass, replace
from typing import Optional

from camera_reasons import STUCK_STEP

RESTART_SECONDS = (45.0, 900.0)  # the pause after a camera's first step, doubled after each up to the second


@dataclass
class Place:
    """A camera's place on the ladder: its last step, the driver restarts it was given (``attempts``), when it is acted
    for again and the pause after that, and when its USB device was reset (None: not yet)."""
    step: int = 0
    attempts: int = 0
    pause: float = RESTART_SECONDS[0]
    next_at: float = 0.0
    reset_at: Optional[float] = None

    def back_off(self, now):
        self.next_at, self.pause = now + self.pause, min(self.pause * 2, RESTART_SECONDS[1])


@dataclass(frozen=True)
class Record:
    """What GET /cameras and the Node say of a camera beside its state and rate (camera_http.report): its step and what
    came of it, why it is stuck (``reason``, a code of camera_reasons.py), and its place on the Orin's USB."""
    step: int = 0  # 0 none, 1 the driver restarted, 2 its USB reset, STUCK_STEP
    attempts: int = 0
    next_attempt_at: Optional[int] = None
    last_action: Optional[str] = None
    last_result: Optional[str] = None
    reason: Optional[str] = None
    diagnosis: Optional[str] = None
    usb: Optional[dict] = None
    usb_advice: Optional[str] = None


class Ladder:
    """``records``: what is said of each camera; ``places``: its place, from its first step until it starts over."""

    def __init__(self, views, wall=time.time):
        self.wall = wall
        self.records = dict.fromkeys(views, Record())
        self.places = defaultdict(Place)

    @property
    def stuck(self):
        """The cameras the ladder gave up on."""
        return {view for view, record in self.records.items() if record.reason}

    def note(self, view, **fields):
        self.records[view] = replace(self.records[view], **fields)

    def mark(self, views, now, timed=True, **fields):
        """What the ladder did for ``views``, as GET /cameras says it; ``timed``: it acts again at their next_at. A
        stuck camera's record keeps its step 3 and why: the repair pipeline, the next retry and Wiring go by them."""
        for view in set(views) - self.stuck:
            place = self.places[view]
            next_at = round(self.wall() + place.next_at - now) if timed else None
            self.note(view, step=place.step, attempts=place.attempts, next_attempt_at=next_at, **fields)

    def start_over(self, view):
        self.places.pop(view, None)
        self.note(view, step=0, attempts=0, next_attempt_at=None, reason=None, diagnosis=None)

    def book(self, views, restarted, result, now):
        """A driver restart for ``views``. With the vendor's service away it is no attempt (a USB reset would not bring
        it back) and not backed off."""
        for view in views:
            place = self.places[view]
            place.step = 1
            if restarted:
                place.attempts += 1
                place.back_off(now)
            else:
                place.next_at = now + RESTART_SECONDS[0]
        self.mark(views, now, last_action="driver_restart", last_result=result)

    def give_up(self, view, reason):
        """``view`` stuck for ``reason`` (camera_reasons.Reason)."""
        self.note(view, step=STUCK_STEP, attempts=self.places[view].attempts, next_attempt_at=None,
                  last_action="stuck", last_result=reason.text, reason=reason.code, diagnosis=None)
