"""The recovery ladder that brings stale and absent cameras back (cameras.py)."""

import json
import time
import uuid
from collections import defaultdict
from pathlib import Path

# Each view by the vendor driver's name of its camera, in the wall's order.
VENDOR = {"head": "head_rgbd", "torso": "torso_rgbd", "wrist_left": "left_wrist_rgbd", "wrist_right": "right_wrist_rgbd"}
VIEWS = tuple(VENDOR)

SLOW_FPS, SLOW_SECONDS, SLOW_RESTART_SECONDS = 10.0, 30.0, 3600.0
GRACE_SECONDS = 90.0
SETTLE_SECONDS = 30.0  # cameras down for less are left alone: a driver restart blanks them for about 25 s
HEALTHY_SECONDS = 300.0  # a camera's ladder starts over once it has sent this long, and a stuck one leaves stuck
STUCK_RETRY_SECONDS = 3600.0  # stuck cameras' driver restarted this often while nothing marks the robot in use
RESTART_SECONDS, RESTARTS = (45.0, 900.0), 2
ANSWER_SECONDS = 300.0  # the orin container's answer is waited for this long
STUCK = "相机需要断电或 USB 复位"
SUSPECT = "疑似硬件：USB 复位后 %d 秒又停，需要断电或现场检查接线"
# Cameras that fall silent within this of each other lost their driver (the robot's driver or motors switched, a
# repair's step, anyone's restart), not themselves: the driver is started again, and no camera's USB device is reset.
TOGETHER_SECONDS = 3.0
ALL_SILENT = "相机驱动重启后所有相机仍然没有画面"
NO_SERVICE_SECONDS = 300.0  # the driver not restartable for this long: the cameras' ladder gives them up
NO_SERVICE = "相机驱动重启不了（%s）：Orin 上的厂商程序没有连上机器人，需要整机重启"
NO_DEVICE = "Orin 的 USB 上没有这路相机（camera_info.json 的序列号），hub 端口断电重上也没回来，需要现场查线或断电"
RESET_FAILED = "USB 复位失败（%s），需要断电"


class Recovery:
    """The ladder that brings stale and absent cameras back, each camera on its own place of it. ``restart`` restarts
    the vendor's camera driver (it raises when the vendor's service is away); ``event(reason, message, kind)`` tells
    the Node; ``directory`` is shared with the orin container."""

    def __init__(self, cameras, restart, directory, event, wall=time.time):
        self.cameras, self.restart, self.event, self.wall = cameras, restart, event, wall
        self.directory = Path(directory)
        self.started = cameras.clock()
        self.records = {view: dict(step=0, attempts=0, next_attempt_at=None, last_action=None, last_result=None,
                                   diagnosis=None, usb=None, usb_advice=None) for view in cameras.views}
        self.slow_at = None  # when the driver was last restarted for a slow camera
        self.since = {view: (False, self.started) for view in cameras.views}  # (down, since when) of each camera
        # Each camera's place on the ladder, from its first step until it has sent for HEALTHY_SECONDS.
        self.ladder = defaultdict(lambda: dict(step=0, attempts=0, pause=RESTART_SECONDS[0], next_at=0.0, reset=False))
        self.stuck = set()  # the cameras the ladder gave up on
        self.restarted_at = -float("inf")  # when the ladder last restarted the driver: its blank is not revive's
        self.unrestarted_since = None  # since when no restart of the driver could be made, or brought frames back
        self.unanswered = False  # the vendor's service failed the last restart
        self.retried_at = None  # when the stuck cameras' driver was last restarted, or a camera given up
        self.reset_at = {}  # when each camera's USB device was last reset
        self.request = None  # the USB reset asked for and not answered yet: (id, when, views)
        self.diagnosing = None  # the stuck cameras' facts asked for and not answered yet: (id, when, views)
        self.usb = {}  # each camera's USB device as the orin container last found it, by the vendor's name
        self.paths = {}  # each camera's USB path as last found on the bus
        for action in ("reset", "diagnose"):  # an earlier run's request, which nobody waits for
            (self.directory / (action + "-request")).unlink(missing_ok=True)

    def mark(self, views, now, timed=True, **fields):
        """What the ladder did for ``views``, as GET /cameras says it; ``timed``: it acts again at their next_at."""
        for view in views:
            place = self.ladder[view]
            self.records[view].update(fields, step=place["step"], attempts=place["attempts"], next_attempt_at=(
                round(self.wall() + place["next_at"] - now) if timed else None))

    def ask(self, action, views, now):
        """The orin container asked to ``action`` (reset, diagnose) the cameras ``views``: (id, when, views)."""
        asked = (uuid.uuid4().hex, now, views)
        new = self.directory / (action + "-request.new")
        new.write_text(json.dumps(dict(id=asked[0], cameras=[VENDOR[view] for view in views])) + "\n")
        new.replace(self.directory / (action + "-request"))
        return asked

    def answer(self, action, asked, now):
        """The orin container's result for ``asked``: None while it is awaited, {} when it did not come in time. The
        request is taken back once answered or no longer waited for: each is done once."""
        try:
            result = json.loads((self.directory / (action + "-result")).read_text())
        except (OSError, ValueError):  # none yet, or being written
            result = {}
        if result.get("id") != asked[0]:
            if now - asked[1] < ANSWER_SECONDS:
                return None
            result = {}
        (self.directory / (action + "-request")).unlink(missing_ok=True)
        return result

    def locate(self):
        """Each camera's USB device as the orin container wrote it, and advice for one that hangs on a hub with fewer
        cameras than another hub on its root port (a colour stream stalled behind two hubs on a root port it shared)."""
        try:
            usb = json.loads((self.directory / "usb").read_text())
        except OSError:  # not found on the Orin yet
            return
        if usb == self.usb:
            return
        self.usb = usb
        for view in self.cameras.views:
            # Moved to another USB port (rewired as usb_advice says, a reset keeps the port): out of stuck, its ladder
            # from the start.
            path = usb.get(VENDOR[view], {}).get("path")
            if view in self.stuck and path and self.paths.get(view, path) != path:
                self.start_over(view)
                self.event("CameraBack", "%s is no longer stuck: it moved to USB %s (was %s)" % (view, path, self.paths[view]), "Normal")
            # Back on the bus after it was given up for not being there (replugged, the Orin powered anew).
            if path and view in self.stuck and self.records[view]["last_result"] == NO_DEVICE:
                self.start_over(view)
                self.event("CameraBack", "%s is no longer stuck: it is on USB %s again" % (view, path), "Normal")
            if path:
                self.paths[view] = path
        paths = {view: usb[VENDOR[view]]["path"] for view in self.cameras.views if VENDOR[view] in usb}
        hubs = defaultdict(list)  # the cameras on each hub (a camera on a root port: on that port)
        for view, path in paths.items():
            hubs[path.rsplit(".", 1)[0]].append(view)
        advice = {}
        for view, path in paths.items():
            root, own = path.split(".")[0], hubs[path.rsplit(".", 1)[0]]
            others = [other for hub, views in hubs.items() if hub.split(".")[0] == root and views is not own
                      and len(views) >= len(own) for other in views]
            if others:
                advice[view] = "与 %s 共用 USB 根口 %s（经 %d 级 hub），建议改接独立根口" % ("、".join(others), root, path.count("."))
        for view in self.cameras.views:
            self.records[view].update(usb=usb.get(VENDOR[view]), usb_advice=advice.get(view))

    def start_over(self, view):
        """``view``'s ladder from its start, out of stuck."""
        self.ladder.pop(view, None)
        self.reset_at.pop(view, None)
        self.stuck.discard(view)
        self.records[view].update(step=0, attempts=0, next_attempt_at=None, diagnosis=None)

    def book(self, views, restarted, result, now):
        """A driver restart for ``views``: an attempt each, and their pauses doubled. The vendor's service away is no
        attempt (a USB reset would not bring it back), and no backoff: tried again in a minute."""
        for view in views:
            place = self.ladder[view]
            place.update(step=1, attempts=place["attempts"] + restarted,
                         next_at=now + (place["pause"] if restarted else RESTART_SECONDS[0]))
            if restarted:
                place["pause"] = min(place["pause"] * 2, RESTART_SECONDS[1])
        self.mark(views, now, last_action="driver_restart", last_result=result)

    def give_up(self, reasons, now):
        """The cameras ``reasons`` names stuck, each for its reason, and their facts asked of the orin container."""
        self.retried_at = now
        for view, reason in reasons.items():
            self.stuck.add(view)
            self.records[view].update(step=3, attempts=self.ladder[view]["attempts"], next_attempt_at=None,
                                      last_action="stuck", last_result=reason, diagnosis=None)
        self.diagnosing = self.ask("diagnose", (self.diagnosing[2] if self.diagnosing else []) + list(reasons), now)

    def restart_drivers(self, views, why):
        """(restarted, what came of it); an Event either way."""
        self.restarted_at = self.cameras.clock()
        try:
            self.restart()
        except Exception as error:  # the vendor's monitor is away or refused: said, and tried again
            self.unanswered = True
            self.event("CameraDriverRestart", "the camera driver was not restarted for %s (%s): %s" % (", ".join(views), why, error), "Warning")
            return False, "vendor service failed: %s" % error
        self.unanswered = False
        self.event("CameraDriverRestart", "the camera driver restarted for %s (%s)" % (", ".join(views), why), "Normal")
        return True, "restarted"

    def tick(self, now):
        """One look, once a second: at most one step."""
        self.locate()
        if self.diagnosing:
            self.diagnosed(now)
        states = self.cameras.states(now)
        for view, state in states.items():
            down = state in ("stale", "absent")
            if down != self.since[view][0]:
                self.since[view] = (down, now)
            if not down and view in self.ladder and now - self.since[view][1] >= HEALTHY_SECONDS:
                # Sent for 5 minutes: its ladder starts over, a stuck camera with it.
                if view in self.stuck:
                    self.event("CameraBack", "%s is no longer stuck: it has sent for %d s" % (view, HEALTHY_SECONDS), "Normal")
                self.start_over(view)
            elif state == "ok" and view not in self.ladder:  # one on its ladder says where it is until it starts over
                self.records[view].update(step=0, attempts=0, next_attempt_at=None)
        down = [view for view, (gone, _) in self.since.items() if gone and view not in self.stuck]
        if self.request and not any(self.since[view][0] for view in self.request[2]):  # back before the Orin reset them
            (self.directory / "reset-request").unlink(missing_ok=True)
            self.request = None
        if now - self.started < GRACE_SECONDS:
            return
        # Down for 30 s, each camera by its own stall: a driver restart's blank of another's is no step.
        active = [view for view in down if now - self.since[view][1] >= SETTLE_SECONDS]
        live = [view for view in self.cameras.views if view not in self.stuck]
        gone = [self.since[view][1] for view in live if self.since[view][0]]
        together = len(live) > 1 and len(gone) == len(live) and max(gone) - min(gone) <= TOGETHER_SECONDS
        restart = active if together else [view for view in active if self.ladder[view]["attempts"] < RESTARTS]
        if self.request:
            return self.reset_answered(restart, now)
        if self.retry_stuck(states, now):
            return
        if not down:
            return self.slow(states, live, now)
        self.climb(active, restart, together, now)

    def retry_stuck(self, states, now):
        """Stuck and still without frames: the driver once an hour, or a USB port reset for cameras off the bus."""
        dark = [view for view in self.stuck if states[view] in ("stale", "absent")]
        retry = RESTART_SECONDS[0] if self.unanswered else STUCK_RETRY_SECONDS
        if not dark or now - self.retried_at < retry:
            return False
        self.retried_at = now
        gone = sorted((view for view in dark if self.records[view]["last_result"] == NO_DEVICE), key=VIEWS.index)
        if gone:  # not on the bus: their ports' power anew
            self.request = self.ask("reset", gone, now)
        elif self.restart_drivers(sorted(dark, key=VIEWS.index), "stuck")[0]:
            self.unrestarted_since = None
        return True

    def climb(self, active, restart, together, now):
        """One ladder step for cameras down past SETTLE_SECONDS: suspect check, driver restart, USB reset, or give up."""
        # Back after its USB reset and stalled again within 5 minutes: the reset does not hold, nor would a restart.
        held = {view: self.cameras.frames[view]["received"] - self.reset_at[view] for view in active if view in self.reset_at
                and self.cameras.frames[view]["received"] is not None}
        suspect = {view: SUSPECT % seconds for view, seconds in held.items() if 0 < seconds < HEALTHY_SECONDS}
        if suspect:
            return self.give_up(suspect, now)
        due = [view for view in active if now >= self.ladder[view]["next_at"]]
        unreset = [view for view in due if not self.ladder[view]["reset"]]
        if set(due) & set(restart):
            # One restart is every camera's that still has restarts to go. A driver that cannot be restarted for
            # NO_SERVICE_SECONDS is no step the ladder has: stuck. Cameras that went silent together lost their driver,
            # not themselves: the restart counts for none of them, and after the same time they are stuck as well.
            restarted, said = self.restart_drivers(restart, "all silent together" if together else "no frames")
            counted = restarted and not together
            self.unrestarted_since = None if counted else self.unrestarted_since or now
            if not counted and now - self.unrestarted_since >= NO_SERVICE_SECONDS:
                self.give_up(dict.fromkeys(restart, ALL_SILENT if restarted else NO_SERVICE % said), now)
            else:
                self.book(restart, counted, said if counted or not restarted else "restarted, all silent together", now)
        elif unreset:
            for view in unreset:
                self.ladder[view]["step"] = 2
            self.request = self.ask("reset", unreset, now)
            self.mark(unreset, now, timed=False, last_action="usb_reset", last_result="asked")
        elif due:
            self.give_up(dict.fromkeys(due, STUCK), now)

    def diagnosed(self, now):
        """The orin container's diagnosis of the stuck cameras, once it answered (it wrote their USB devices before)."""
        result = self.answer("diagnose", self.diagnosing, now)
        if result is None:
            return
        for view in self.diagnosing[2]:
            diagnosis = result["cameras"][VENDOR[view]] if result else "orin 容器没有回答"
            if view in self.stuck:
                self.records[view]["diagnosis"] = diagnosis
            self.event("CameraStuck", "%s: %s；%s" % (view, self.records[view]["last_result"], diagnosis), "Warning")
        self.diagnosing = None

    def reset_answered(self, restart, now):
        """The USB reset asked for, once the orin container answered: the cameras reset get the driver once more,
        which counts for every other camera down in ``restart``; those not on the bus or refused are stuck."""
        result = self.answer("reset", self.request, now)
        if result is None:
            return
        views, self.request = self.request[2], None
        detail = result.get("detail", "the orin container did not answer")
        reset = [view for view in views if VENDOR[view] in result.get("reset", ())]
        missing = [view for view in views if VENDOR[view] in result.get("missing", ())]
        failed = {view: RESET_FAILED % result["failed"][VENDOR[view]] for view in views if VENDOR[view] in result.get("failed", {})}
        self.event("CameraUsbReset", "USB reset of %s: %s" % (", ".join(views), detail), "Normal" if result.get("ok") else "Warning")
        # Not run (ssh, the Orin or the orin container away): asked again after its pause, nothing blanked.
        unrun = [view for view in views if view not in reset + missing and view not in failed]
        for view in unrun:
            place = self.ladder[view]
            place["next_at"] = now + place["pause"]
            place["pause"] = min(place["pause"] * 2, RESTART_SECONDS[1])
        self.mark(unrun, now, last_action="usb_reset", last_result=detail)
        if missing or failed:
            self.give_up(dict(dict.fromkeys(missing, NO_DEVICE), **failed), now)
        if not reset:
            return
        others = [view for view in restart if view not in views]
        restarted, said = self.restart_drivers(reset + others, "after the USB reset" + (
            " of %s" % ", ".join(reset) if others else ""))
        # From the restart's end: frames while the driver restarts are not the reset's.
        self.reset_at.update(dict.fromkeys(reset, self.cameras.clock()))
        for view in reset:
            self.ladder[view].update(reset=True, next_at=now + RESTART_SECONDS[0])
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
                self.records[view].update(step=1, attempts=1, last_action="driver_restart", last_result=result,
                                          next_attempt_at=round(self.wall() + SLOW_RESTART_SECONDS))
