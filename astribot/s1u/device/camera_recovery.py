"""The recovery ladder that brings stale and absent cameras back (cameras.py)."""

import time
from collections import defaultdict
from dataclasses import dataclass, replace
from typing import NamedTuple, Optional

from camera_orin import VENDOR, VIEWS, OrinRequests
from camera_reasons import (ALL_SILENT, HEAD_CHECKS, MISWIRED, NO_DEVICE, NO_DIAGNOSIS, NO_SERVICE, OFF_BUS,
                            RESET_FAILED, STOPPED, STUCK, SUSPECT, UNANSWERING, Reason, wiring_advice)

SLOW_FPS, SLOW_SECONDS, SLOW_RESTART_SECONDS = 10.0, 30.0, 3600.0
GRACE_SECONDS = 90.0
SETTLE_SECONDS = 30.0  # cameras down for less are left alone: a driver restart blanks them for about 25 s
HEALTHY_SECONDS = 300.0  # a camera's ladder starts over once it has sent this long, and a stuck one leaves stuck
STUCK_RETRY_SECONDS = 3600.0  # stuck cameras' driver restarted this often while nothing marks the robot in use
RESTART_SECONDS, RESTARTS = (45.0, 900.0), 2
# Cameras that fall silent within this of each other lost their driver (the robot's driver or motors switched, a
# repair's step, anyone's restart), not themselves: the driver is started again, and no camera's USB device is reset.
TOGETHER_SECONDS = 3.0
NO_SERVICE_SECONDS = 300.0  # the driver not restartable for this long: the cameras' ladder gives them up
MEAN_SECONDS, SHORT_FPS = 300, 20.0  # under it over this long, of 30: two driver restarts' blanks do not reach it
LINK_STOPS = 5  # the head's stream brought back this often in an hour: the robot reads degraded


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
    step: int = 0  # 0 none, 1 the driver restarted, 2 its USB reset, 3 stuck
    attempts: int = 0
    next_attempt_at: Optional[int] = None
    last_action: Optional[str] = None
    last_result: Optional[str] = None
    reason: Optional[str] = None
    diagnosis: Optional[str] = None
    usb: Optional[dict] = None
    usb_advice: Optional[str] = None


class Since(NamedTuple):
    """Whether a camera is down, else sends, and since when."""
    down: bool
    at: float


def after_reset(views, result):
    """The cameras of ``views`` by the orin container's ``result`` of their USB reset: those reset, and those lost, not
    on the bus or refused, each with its Reason."""
    reset, missing = ([view for view in views if VENDOR[view] in result.get(how, ())] for how in ("reset", "missing"))
    ports, failures = result.get("unanswering", ()), result.get("failed", {})
    absent = UNANSWERING.of("、".join(ports)) if len(ports) >= len(missing) else NO_DEVICE
    failed = {view: RESET_FAILED.of(failures[VENDOR[view]]) for view in views if VENDOR[view] in failures}
    return reset, dict(dict.fromkeys(missing, absent), **failed)


class Recovery:
    """The ladder that brings stale and absent cameras back, each camera on its own place of it. ``restart`` restarts
    the vendor's camera driver (it raises when the vendor's service is away); ``event(reason, message, kind)`` tells
    the Node; ``directory`` is shared with the orin container."""

    def __init__(self, cameras, restart, directory, event, wall=time.time):
        self.cameras, self.restart, self.event, self.wall = cameras, restart, event, wall
        self.orin = OrinRequests(directory)
        self.started = cameras.clock()
        self.records = dict.fromkeys(cameras.views, Record())
        self.slow_at = None  # when the driver was last restarted for a slow camera
        self.since = {view: Since(False, self.started) for view in cameras.views}
        # Each camera's place on the ladder, from its first step until it has sent for HEALTHY_SECONDS.
        self.ladder = defaultdict(Place)
        self.miswired = set()  # the stuck cameras that lose frames to the head on their root port (wiring_advice)
        self.restarted_at = -float("inf")  # when the ladder last restarted the driver: its blank is not revive's
        self.unrestarted_since = None  # since when no restart of the driver could be made, or brought frames back
        self.unanswered = False  # the vendor's service failed the last restart
        self.retried_at = None  # when the stuck cameras' driver was last restarted, or a camera given up
        self.request = None  # the USB reset asked for and not answered yet (Asked)
        self.diagnosing = None  # the stuck cameras' facts asked for and not answered yet (Asked)
        self.usb = {}  # each camera's USB device as the orin container last found it, by the vendor's name
        self.paths = {}  # each camera's USB path as last found on the bus
        self.stops = 0  # how often the head's stream stopped in the last hour and was brought back

    @property
    def stuck(self):
        """The cameras the ladder gave up on."""
        return {view for view, record in self.records.items() if record.reason}

    def note(self, view, **fields):
        self.records[view] = replace(self.records[view], **fields)

    def mark(self, views, now, timed=True, **fields):
        """What the ladder did for ``views``, as GET /cameras says it; ``timed``: it acts again at their next_at. A
        stuck camera's record keeps its step 3 and why: the repair pipeline, the next retry and replugged go by them."""
        for view in set(views) - self.stuck:
            place = self.ladder[view]
            next_at = round(self.wall() + place.next_at - now) if timed else None
            self.note(view, step=place.step, attempts=place.attempts, next_attempt_at=next_at, **fields)

    def locate(self):
        """Each camera's USB device as the orin container wrote it, and what is wrong with its link or wiring."""
        usb = self.orin.usb()
        if usb is None or usb == self.usb:
            return
        self.usb = usb
        paths = {view: usb[VENDOR[view]]["path"] for view in self.cameras.views if VENDOR[view] in usb}
        for view, path in paths.items():
            if view in self.stuck:
                self.replugged(view, path)
            self.paths[view] = path
        advice = wiring_advice(paths)
        for view in self.miswired - advice.keys():
            self.start_over(view, "it no longer shares the head's USB root port")
        self.stops = usb.get(VENDOR["head"], {}).get("stops", 0)
        if self.stops:
            advice["head"] = STOPPED % self.stops + HEAD_CHECKS
        for view in self.cameras.views:
            self.note(view, usb=usb.get(VENDOR[view]), usb_advice=advice.get(view))

    def replugged(self, view, path):
        """The stuck ``view`` found on the USB ``path``: its ladder from the start where it moved to another port
        (rewired as usb_advice says, a reset keeps the port) or was given up for not being on the bus (the Orin powered
        anew)."""
        before = self.paths.get(view, path)
        if before != path:
            self.start_over(view, "it moved to USB %s (was %s)" % (path, before))
        elif self.records[view].reason in OFF_BUS:
            self.start_over(view, "it is on USB %s again" % path)

    def start_over(self, view, why):
        """``view``'s ladder from its start; one that was stuck is no longer (``why``)."""
        if view in self.stuck:
            self.event("CameraBack", "%s is no longer stuck: %s" % (view, why), "Normal")
        self.ladder.pop(view, None)
        self.miswired.discard(view)
        self.note(view, step=0, attempts=0, next_attempt_at=None, reason=None, diagnosis=None)

    def book(self, views, restarted, result, now):
        """A driver restart for ``views``: an attempt each, and their pauses doubled. The vendor's service away is no
        attempt (a USB reset would not bring it back), and no backoff: tried again in a minute."""
        for view in views:
            place = self.ladder[view]
            place.step = 1
            if restarted:
                place.attempts += 1
                place.back_off(now)
            else:
                place.next_at = now + RESTART_SECONDS[0]
        self.mark(views, now, last_action="driver_restart", last_result=result)

    def give_up(self, reasons, now):
        """The cameras of ``reasons`` stuck, each for its Reason, and their facts asked of the orin container."""
        self.retried_at = now
        for view, reason in reasons.items():
            self.note(view, step=3, attempts=self.ladder[view].attempts, next_attempt_at=None, last_action="stuck",
                      last_result=reason.text, reason=reason.code, diagnosis=None)
        awaited = self.diagnosing.views if self.diagnosing else []
        self.diagnosing = self.orin.ask("diagnose", awaited + list(reasons), now)

    def restart_drivers(self, views, why):
        """(restarted, what came of it); an Event either way."""
        self.restarted_at = self.cameras.clock()
        try:
            self.restart()
        except Exception as error:  # the vendor's monitor is away or refused: said, and tried again
            self.unanswered = True
            self.event("CameraDriverRestart", "the camera driver was not restarted for %s (%s): %s" % (
                ", ".join(views), why, error), "Warning")
            return False, "vendor service failed: %s" % error
        self.unanswered = False
        self.event("CameraDriverRestart", "the camera driver restarted for %s (%s)" % (", ".join(views), why), "Normal")
        return True, "restarted"

    def tick(self, now):
        """One look, once a second."""
        self.locate()
        if self.diagnosing:
            self.diagnosed(now)
        states = self.cameras.states(now)
        self.track(states, now)
        # Back before the Orin reset them.
        if self.request and not any(self.since[view].down for view in self.request.views):
            self.orin.withdraw("reset")
            self.request = None
        if now - self.started >= GRACE_SECONDS:
            self.step(states, now)

    def step(self, states, now):
        """At most one step, for the first of these that has one: the reset under way, a wrist's wiring, the stuck
        cameras, those down, the slow ones."""
        live = [view for view in self.cameras.views if view not in self.stuck]
        down = [view for view in live if self.since[view].down]
        # Down for 30 s, each camera by its own stall: a driver restart's blank of another's is no step.
        active = [view for view in down if now - self.since[view].at >= SETTLE_SECONDS]
        together = self.silent_together(live, down)
        restart = active if together else [view for view in active if self.ladder[view].attempts < RESTARTS]
        if self.request:
            self.reset_answered(restart, now)
        elif self.find_miswired(now) or self.retry_stuck(states, now):
            return
        elif down:
            self.climb(active, restart, together, now)
        else:
            self.slow(states, live, now)

    def track(self, states, now):
        """Since when each camera is down or sends; one that has sent for HEALTHY_SECONDS starts its ladder over."""
        for view, state in states.items():
            down = state in ("stale", "absent")
            if down != self.since[view].down:
                self.since[view] = Since(down, now)
            sent_long = not down and now - self.since[view].at >= HEALTHY_SECONDS
            if sent_long and view in self.ladder and view not in self.miswired:
                self.start_over(view, "it has sent for %d s" % HEALTHY_SECONDS)
            elif state == "ok" and view not in self.ladder:  # one on its ladder says where it is until it starts over
                self.note(view, step=0, attempts=0, next_attempt_at=None)

    def silent_together(self, live, down):
        """Whether every camera that is not stuck fell silent within TOGETHER_SECONDS: they lost their driver."""
        if len(live) < 2 or len(down) < len(live):
            return False
        fell_at = [self.since[view].at for view in down]
        return max(fell_at) - min(fell_at) <= TOGETHER_SECONDS

    def find_miswired(self, now):
        """Whether a wrist was found losing its frames to the head on its root port: stuck, for the plugs to be
        moved."""
        if now - self.started < MEAN_SECONDS or self.cameras.fps("head", MEAN_SECONDS) < SHORT_FPS:
            return False
        # Not the head's advice: the head is not short.
        short = [view for view in self.cameras.views if self.cameras.fps(view, MEAN_SECONDS) < SHORT_FPS]
        advice = {view: self.records[view].usb_advice for view in short if self.records[view].usb_advice}
        self.miswired = set(advice)
        found = {view: Reason(MISWIRED.code, why) for view, why in advice.items()
                 if view not in self.stuck or self.records[view].last_result != why}
        if found:
            self.give_up(found, now)
        return bool(found)

    def retry_stuck(self, states, now):
        """Stuck and still without frames: the driver once an hour, or a USB port reset for cameras off the bus."""
        dark = [view for view in self.stuck - self.miswired if states[view] in ("stale", "absent")]
        retry = RESTART_SECONDS[0] if self.unanswered else STUCK_RETRY_SECONDS
        if not dark or now - self.retried_at < retry:
            return False
        self.retried_at = now
        gone = sorted((view for view in dark if self.records[view].reason in OFF_BUS), key=VIEWS.index)
        if gone:  # not on the bus: their ports' power anew
            self.request = self.orin.ask("reset", gone, now)
        elif self.restart_drivers(sorted(dark, key=VIEWS.index), "stuck")[0]:
            self.unrestarted_since = None
        return True

    def climb(self, active, restart, together, now):
        """One ladder step for cameras down past SETTLE_SECONDS: suspect check, driver restart, USB reset, or give
        up."""
        suspect = self.suspects(active)
        if suspect:
            return self.give_up(suspect, now)
        due = [view for view in active if now >= self.ladder[view].next_at]
        unreset = [view for view in due if self.ladder[view].reset_at is None]
        if set(due) & set(restart):  # one restart is every camera's that still has restarts to go
            self.restart_silent(restart, together, now)
        elif unreset:
            for view in unreset:
                self.ladder[view].step = 2
            self.request = self.orin.ask("reset", unreset, now)
            self.mark(unreset, now, timed=False, last_action="usb_reset", last_result="asked")
        elif due:
            self.give_up(dict.fromkeys(due, STUCK), now)

    def suspects(self, active):
        """The cameras back after their USB reset and stalled again within HEALTHY_SECONDS, each with its reason: the
        reset does not hold, nor would a restart."""
        found = {}
        for view in active:
            received, reset_at = self.cameras.frames[view]["received"], self.ladder[view].reset_at
            if reset_at is not None and received is not None and 0 < received - reset_at < HEALTHY_SECONDS:
                suspect = SUSPECT.of(received - reset_at)
                found[view] = suspect._replace(text=suspect.text + HEAD_CHECKS) if view == "head" else suspect
        return found

    def restart_silent(self, views, together, now):
        """The driver restarted for ``views``. A driver that cannot be restarted for NO_SERVICE_SECONDS is no step the
        ladder has: stuck. Cameras that went silent ``together`` lost their driver, not themselves: the restart counts
        for none of them, and after the same time they are stuck as well."""
        restarted, said = self.restart_drivers(views, "all silent together" if together else "no frames")
        if restarted and not together:
            self.unrestarted_since = None
            return self.book(views, True, said, now)
        if self.unrestarted_since is None:
            self.unrestarted_since = now
        if now - self.unrestarted_since >= NO_SERVICE_SECONDS:
            self.give_up(dict.fromkeys(views, ALL_SILENT if restarted else NO_SERVICE.of(said)), now)
        else:
            self.book(views, False, "restarted, all silent together" if restarted else said, now)

    def diagnosed(self, now):
        """The orin container's diagnosis of the stuck cameras, once it answered (it wrote their USB devices before)."""
        result = self.orin.answer("diagnose", self.diagnosing, now)
        if result is None:
            return
        for view in self.diagnosing.views:
            diagnosis = result["cameras"][VENDOR[view]] if result else NO_DIAGNOSIS
            if view in self.stuck:
                self.note(view, diagnosis=diagnosis)
            self.event("CameraStuck", "%s: %s；%s" % (view, self.records[view].last_result, diagnosis), "Warning")
        self.diagnosing = None

    def reset_answered(self, restart, now):
        """The USB reset asked for, once the orin container answered: the cameras lost under it are stuck, those reset
        get the driver once more, and those it did not run for are asked for again."""
        result = self.orin.answer("reset", self.request, now)
        if result is None:
            return
        views, self.request = self.request.views, None
        detail = result.get("detail", "the orin container did not answer")
        self.event("CameraUsbReset", "USB reset of %s: %s" % (", ".join(views), detail),
                   "Normal" if result.get("ok") else "Warning")
        reset, lost = after_reset(views, result)
        unrun = [view for view in views if view not in reset and view not in lost]
        for view in unrun:  # ssh, the Orin or the orin container away: nothing blanked
            self.ladder[view].back_off(now)
        self.mark(unrun, now, last_action="usb_reset", last_result=detail)
        if lost:
            self.give_up(lost, now)
        if reset:
            self.restart_reset(reset, [view for view in restart if view not in views], detail, now)

    def restart_reset(self, reset, others, detail, now):
        """The driver restarted for the cameras ``reset``, which counts for the ``others`` down as well."""
        restarted, said = self.restart_drivers(reset + others, "after the USB reset" + (
            " of %s" % ", ".join(reset) if others else ""))
        for view in reset:
            # From the restart's end: frames while the driver restarts are not the reset's.
            self.ladder[view].reset_at = self.cameras.clock()
            self.ladder[view].next_at = now + RESTART_SECONDS[0]
        self.mark(reset, now, last_action="usb_reset", last_result="%s; driver %s" % (detail, said))
        self.book(others, restarted, said, now)

    def slow(self, states, live, now):
        """No camera down: the driver restarted once an hour for slow cameras."""
        if live:  # some camera sends: the driver was restarted
            self.unrestarted_since = None
        slow = [view for view, state in states.items() if state == "slow" and view not in self.stuck]
        if slow and (self.slow_at is None or now - self.slow_at >= SLOW_RESTART_SECONDS):
            self.slow_at = now
            _, result = self.restart_drivers(slow, "under %d frames a second" % SLOW_FPS)
            for view in slow:
                self.note(view, step=1, attempts=1, last_action="driver_restart", last_result=result,
                          next_attempt_at=round(self.wall() + SLOW_RESTART_SECONDS))
