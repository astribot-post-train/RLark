"""The recovery ladder that brings stale and absent cameras back (cameras.py)."""

import time
from typing import NamedTuple

from camera_driver import DriverRestarts
from camera_ladder import RESTART_SECONDS, Ladder
from camera_orin import VENDOR, VIEWS, OrinRequest, usb_devices
from camera_reasons import (ALL_SILENT, HEAD_CHECKS, MISWIRED, NO_DEVICE, NO_DIAGNOSIS, NO_SERVICE, OFF_BUS,
                            RESET_FAILED, STUCK, STUCK_STEP, SUSPECT, UNANSWERING, Reason)
from camera_wiring import MEAN_SECONDS, Wiring

SLOW_FPS, SLOW_SECONDS, SLOW_RESTART_SECONDS = 10.0, 30.0, 3600.0
GRACE_SECONDS = 90.0
SETTLE_SECONDS = 30.0  # cameras down for less are left alone: a driver restart blanks them for about 25 s
HEALTHY_SECONDS = 300.0  # a camera's ladder starts over once it has sent this long, and a stuck one leaves stuck
STUCK_RETRY_SECONDS = 3600.0  # stuck cameras' driver restarted this often while nothing marks the robot in use
RESTARTS = 2  # of the driver for a camera, before its USB device is reset
# Cameras that fall silent within this of each other lost their driver (the robot's driver or motors switched, a
# repair's step, anyone's restart), not themselves: the driver is started again, and no camera's USB device is reset.
TOGETHER_SECONDS = 3.0
NO_SERVICE_SECONDS = 300.0  # the driver not restartable for this long: the cameras' ladder gives them up
LINK_STOPS = 5  # the head's stream brought back this often in an hour: the robot reads degraded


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
    """Each camera on its own place of the ladder. ``restart`` and ``event``: DriverRestarts'; ``directory`` is shared
    with the orin container."""

    def __init__(self, cameras, restart, directory, event, wall=time.time):
        self.cameras, self.directory, self.event = cameras, directory, event
        self.driver, self.wiring = DriverRestarts(restart, event, cameras.clock), Wiring(cameras)
        self.reset, self.diagnosis = OrinRequest(directory, "reset"), OrinRequest(directory, "diagnose")
        self.ladder = Ladder(cameras.views, wall)
        self.started = cameras.clock()
        self.since = {view: Since(False, self.started) for view in cameras.views}
        self.slow_at = None  # when the driver was last restarted for a slow camera
        self.retried_at = None  # when the stuck cameras' driver was last restarted, or a camera given up

    def locate(self):
        """Each camera's USB device as the orin container wrote it, and what is wrong with its link or wiring."""
        usb = usb_devices(self.directory)
        if usb is None or usb == self.wiring.usb:
            return
        for view, why in self.wiring.locate(usb, self.ladder.records).items():
            self.start_over(view, why)
        for view in self.cameras.views:
            self.ladder.note(view, usb=usb.get(VENDOR[view]), usb_advice=self.wiring.advice.get(view))

    def start_over(self, view, why):
        """``view``'s ladder from its start; one that was stuck is no longer (``why``)."""
        if view in self.ladder.stuck:
            self.event("CameraBack", "%s is no longer stuck: %s" % (view, why), "Normal")
        self.wiring.miswired.discard(view)
        self.ladder.start_over(view)

    def give_up(self, reasons, now):
        """The cameras of ``reasons`` stuck, each for its Reason, and their facts asked of the orin container."""
        self.retried_at = now
        for view, reason in reasons.items():
            self.ladder.note(view, step=STUCK_STEP, attempts=self.ladder.places[view].attempts, next_attempt_at=None,
                             last_action="stuck", last_result=reason.text, reason=reason.code, diagnosis=None)
        self.diagnosis.ask(self.diagnosis.views + list(reasons), now)

    def tick(self, now):
        self.locate()
        if self.diagnosis.views:
            self.diagnosed(now)
        states = self.cameras.states(now)
        self.track(states, now)
        # Back before the Orin reset them.
        if self.reset.views and not any(self.since[view].down for view in self.reset.views):
            self.reset.withdraw()
        if now - self.started >= GRACE_SECONDS:
            self.step(states, now)

    def step(self, states, now):
        """At most one step, for the first that has one."""
        live = [view for view in self.cameras.views if view not in self.ladder.stuck]
        down = [view for view in live if self.since[view].down]
        # Down for 30 s, each camera by its own stall: a driver restart's blank of another's is no step.
        active = [view for view in down if now - self.since[view].at >= SETTLE_SECONDS]
        together = self.silent_together(live, down)
        restart = active if together else [view for view in active if self.ladder.places[view].attempts < RESTARTS]
        if self.reset.views:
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
            if sent_long and view in self.ladder.places and view not in self.wiring.miswired:
                self.start_over(view, "it has sent for %d s" % HEALTHY_SECONDS)
            elif state == "ok" and view not in self.ladder.places:  # one with a place says it until it starts over
                self.ladder.note(view, step=0, attempts=0, next_attempt_at=None)

    def silent_together(self, live, down):
        """Whether every camera that is not stuck fell silent within TOGETHER_SECONDS: they lost their driver."""
        if len(live) < 2 or len(down) < len(live):
            return False
        fell_at = [self.since[view].at for view in down]
        return max(fell_at) - min(fell_at) <= TOGETHER_SECONDS

    def find_miswired(self, now):
        """Whether a wrist was found losing its frames to the head on its root port: stuck, for the plugs to be
        moved."""
        if now - self.started < MEAN_SECONDS:
            return False
        found = {view: Reason(MISWIRED.code, why) for view, why in self.wiring.find_miswired().items()
                 if view not in self.ladder.stuck or self.ladder.records[view].last_result != why}
        if found:
            self.give_up(found, now)
        return bool(found)

    def retry_stuck(self, states, now):
        """Stuck and still without frames: the driver once an hour, or a USB port reset for cameras off the bus."""
        dark = [view for view in self.ladder.stuck - self.wiring.miswired if states[view] in ("stale", "absent")]
        retry = RESTART_SECONDS[0] if self.driver.unanswered else STUCK_RETRY_SECONDS
        if not dark or now - self.retried_at < retry:
            return False
        self.retried_at = now
        gone = sorted((view for view in dark if self.ladder.records[view].reason in OFF_BUS), key=VIEWS.index)
        if gone:  # not on the bus: their ports' power anew
            self.reset.ask(gone, now)
        elif self.driver.make(sorted(dark, key=VIEWS.index), "stuck")[0]:
            self.driver.not_in_vain()
        return True

    def climb(self, active, restart, together, now):
        """One ladder step for cameras down past SETTLE_SECONDS."""
        suspect = self.suspects(active)
        if suspect:
            return self.give_up(suspect, now)
        due = [view for view in active if now >= self.ladder.places[view].next_at]
        unreset = [view for view in due if self.ladder.places[view].reset_at is None]
        if set(due) & set(restart):  # one restart is every camera's that still has restarts to go
            self.restart_silent(restart, together, now)
        elif unreset:
            for view in unreset:
                self.ladder.places[view].step = 2
            self.reset.ask(unreset, now)
            self.ladder.mark(unreset, now, timed=False, last_action="usb_reset", last_result="asked")
        elif due:
            self.give_up(dict.fromkeys(due, STUCK), now)

    def suspects(self, active):
        """The cameras back after their USB reset and stalled again within HEALTHY_SECONDS, each with its reason: the
        reset does not hold, nor would a restart."""
        found = {}
        for view in active:
            received, reset_at = self.cameras.frames[view]["received"], self.ladder.places[view].reset_at
            if reset_at is not None and received is not None and 0 < received - reset_at < HEALTHY_SECONDS:
                suspect = SUSPECT.of(received - reset_at)
                found[view] = suspect._replace(text=suspect.text + HEAD_CHECKS) if view == "head" else suspect
        return found

    def restart_silent(self, views, together, now):
        """The driver restarted for ``views``. A driver that cannot be restarted for NO_SERVICE_SECONDS is no step the
        ladder has: stuck. Cameras that went silent ``together`` lost their driver, not themselves: the restart counts
        for none of them, and after the same time they are stuck as well."""
        restarted, said = self.driver.make(views, "all silent together" if together else "no frames")
        if restarted and not together:
            self.driver.not_in_vain()
            self.ladder.book(views, True, said, now)
        elif self.driver.vain_seconds(now) >= NO_SERVICE_SECONDS:
            self.give_up(dict.fromkeys(views, ALL_SILENT if restarted else NO_SERVICE.of(said)), now)
        else:
            self.ladder.book(views, False, "restarted, all silent together" if restarted else said, now)

    def diagnosed(self, now):
        """The orin container's diagnosis of the stuck cameras, once it answered (it wrote their USB devices before)."""
        answered = self.diagnosis.answer(now)
        if answered is None:
            return
        views, result = answered
        for view in views:
            diagnosis = result["cameras"][VENDOR[view]] if result else NO_DIAGNOSIS
            if view in self.ladder.stuck:
                self.ladder.note(view, diagnosis=diagnosis)
            said = self.ladder.records[view].last_result
            self.event("CameraStuck", "%s: %s；%s" % (view, said, diagnosis), "Warning")

    def reset_answered(self, restart, now):
        """The USB reset asked for, once the orin container answered: the cameras lost under it are stuck, those reset
        get the driver once more, and those it did not run for are asked for again."""
        answered = self.reset.answer(now)
        if answered is None:
            return
        views, result = answered
        detail = result.get("detail", "the orin container did not answer")
        self.event("CameraUsbReset", "USB reset of %s: %s" % (", ".join(views), detail),
                   "Normal" if result.get("ok") else "Warning")
        reset, lost = after_reset(views, result)
        unrun = [view for view in views if view not in reset and view not in lost]
        for view in unrun:  # ssh, the Orin or the orin container away: nothing blanked
            self.ladder.places[view].back_off(now)
        self.ladder.mark(unrun, now, last_action="usb_reset", last_result=detail)
        if lost:
            self.give_up(lost, now)
        if reset:
            self.restart_reset(reset, [view for view in restart if view not in views], detail, now)

    def restart_reset(self, reset, others, detail, now):
        """The driver restarted for the cameras ``reset``, which counts for the ``others`` down as well."""
        restarted, said = self.driver.make(reset + others, "after the USB reset" + (
            " of %s" % ", ".join(reset) if others else ""))
        for view in reset:
            # From the restart's end: frames while the driver restarts are not the reset's.
            self.ladder.places[view].reset_at = self.cameras.clock()
            self.ladder.places[view].next_at = now + RESTART_SECONDS[0]
        self.ladder.mark(reset, now, last_action="usb_reset", last_result="%s; driver %s" % (detail, said))
        self.ladder.book(others, restarted, said, now)

    def slow(self, states, live, now):
        """No camera down: the driver restarted once an hour for slow cameras."""
        if live:  # some camera sends: the driver was restarted
            self.driver.not_in_vain()
        slow = [view for view, state in states.items() if state == "slow" and view not in self.ladder.stuck]
        if slow and (self.slow_at is None or now - self.slow_at >= SLOW_RESTART_SECONDS):
            self.slow_at = now
            _, result = self.driver.make(slow, "under %d frames a second" % SLOW_FPS)
            for view in slow:
                self.ladder.note(view, step=1, attempts=1, last_action="driver_restart", last_result=result,
                                 next_attempt_at=round(self.ladder.wall() + SLOW_RESTART_SECONDS))
