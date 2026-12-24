"""Coordinate one S1U roll call through Home and a node-local hardware adapter (roll_call_adapter.py)."""

import re
import sqlite3
import threading
import time

from roll_call_adapter import ADAPTER_ERRORS, Adapter
from roll_call_record import ACTIVE, Operations

SPEAK_INTERVAL = 5.0
POLL = 0.25
HOME_TIMEOUT = 15.0
LAMP_TIMEOUT = 2.0
UUID4 = re.compile("[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}")


class Interrupted(Exception):
    """The roll call under way ends, for the reason it holds."""


class RollCall:
    """One roll call at a time, each request's outcome kept in the database ``path`` (roll_call_record.py): a request
    seen again is answered from there, never run again, and one this service was stopped under is stopped at its next
    start. ``under_way``: ``pose``'s roll_call; ``station_refusal()``: why its Station admits none now, or ""."""

    def __init__(self, pose, station_refusal, path, adapter):
        self.pose, self.robot, self.under_way = pose, pose.robot, pose.roll_call
        self.station_refusal, self.adapter = station_refusal, adapter
        self.lock, self.wake = threading.RLock(), threading.Event()
        self.permit = None
        self.operations = Operations(path)
        last = self.under_way.current = self.operations.last()
        if self.under_way.active():
            self.under_way.interrupt("stop" if last["reason"] == "stop" else "service_restarted")
            self.wake.set()

    def snapshot(self):
        return dict(self.under_way.current, available=self.adapter.available())

    def update(self, operation, phase, reason=""):
        updated = dict(operation, phase=phase, reason=reason)
        with self.lock:
            self.operations.save(updated)
            self.under_way.current = updated
        self.robot.changed.set()

    def refusal(self, robot_id):
        labels = self.robot.node.labels
        if labels.get("rlark.io/robot-holder") != "rlark":
            return "held_by_vendor"
        if labels.get("rlark.io/robot-id") != robot_id:
            return "robot_identity_changed"
        # A person's roll call takes the robot from its Run.
        return self.station_refusal() or self.pose.refusal(take=True)

    def request(self, body):
        """A person's request, its request_id a UUID v4 (empty: a status of the last one)."""
        action, request_id = body.get("action"), body.get("request_id")
        operation = dict(request_id=request_id, node_uid=body.get("node_uid"))
        of_the_last = action == "roll_call_status" and request_id == ""
        identified = isinstance(request_id, str) and UUID4.fullmatch(request_id)
        if not operation["node_uid"] or not (identified or of_the_last):
            return 400, dict(reason="invalid_roll_call_request")
        if self.robot.node.metadata.get("uid") != operation["node_uid"]:
            return 409, dict(reason="robot_identity_changed")
        if action == "roll_call_status":
            return self.status(operation)
        if action == "roll_call_stop":
            return self.ask_to_stop(operation)
        robot_id = body.get("robot_id")
        if not robot_id:
            return 409, dict(reason="missing_robot_id")
        if action == "roll_call_check":
            return self.check(operation, robot_id)
        return self.start(operation, robot_id, body.get("before"))

    def status(self, operation):
        with self.lock:
            found = self.operations.find(operation) if operation["request_id"] else self.snapshot()
        if not found or found.get("node_uid", operation["node_uid"]) != operation["node_uid"]:
            return 404, dict(reason="roll_call_not_found")
        return 200, found

    def check(self, operation, robot_id):
        """Whether a roll call may start; the permit for start is this request's alone, until its ``before``."""
        with self.lock:
            previous = self.operations.find(operation)
            if previous:
                return 200, previous
            if self.under_way.active():
                return 409, dict(reason="roll_call_busy")
        refused = self.refusal(robot_id)
        if refused:
            return 409, dict(reason=refused)
        try:
            ready = self.adapter.available() and self.adapter("check", operation, text=robot_id + "，我在")["ready"]
        except ADAPTER_ERRORS:
            ready = False
        if not ready:
            return 409, dict(reason="roll_call_unavailable")
        status, answer = self.pose.check(take=True)
        if status == 200:
            with self.lock:
                self.permit = (operation, robot_id, answer["before"])
        return status, answer

    def start(self, operation, robot_id, before):
        with self.lock:
            previous = self.operations.find(operation)
            if previous:
                return 200, previous
            if self.permit != (operation, robot_id, before) or time.monotonic() >= before:
                return 409, dict(reason="expired")
            self.permit = None
            refused = "roll_call_busy" if self.under_way.active() else self.refusal(robot_id)
            if refused:
                return 409, dict(reason=refused)
            if not self.adapter.available():
                return 409, dict(reason="roll_call_unavailable")
            self.under_way.reason = ""
            self.under_way.cancel.clear()
            operation = dict(operation, robot_id=robot_id)
            self.update(operation, "homing")
            status, answer = self.pose.begin(before, take=True)
            if status != 202:
                self.update(operation, "failed", answer["reason"])
                return status, self.under_way.current
            self.wake.set()
            return 202, self.under_way.current

    def ask_to_stop(self, operation):
        with self.lock:
            previous = self.operations.find(operation)
            if previous and previous["phase"] not in ACTIVE:
                return 200, previous
            if any(self.under_way.current.get(name) != operation[name] for name in operation):
                # A stop may overtake the start. Remember it without replacing the active operation.
                self.operations.close_ahead(operation)
                return 200, dict(operation, phase="closed", reason="stop")
            self.under_way.interrupt("stop")
            if self.under_way.current["phase"] not in ("stopping", "stop_unconfirmed"):
                self.update(self.under_way.current, "stopping", "stop")
            return 202, self.under_way.current

    def watch(self, operation):
        if self.under_way.cancel.is_set():
            raise Interrupted(self.under_way.reason)
        same_node = self.robot.node.metadata.get("uid") == operation["node_uid"]
        refused = self.refusal(operation["robot_id"]) if same_node else "robot_identity_changed"
        if refused:
            raise Interrupted(refused)

    def alive(self, operation):
        state = self.adapter("status", operation)
        if not state["nodding"]:
            raise RuntimeError("roll call lost its nod")
        return state

    def wait(self, operation, until, late):
        """One POLL of a wait that must end by ``until``, else the roll call fails for ``late``."""
        if self.under_way.cancel.wait(POLL) or time.monotonic() >= until:
            raise Interrupted(self.under_way.reason or late)
        self.watch(operation)

    def run(self, operation):
        until = time.monotonic() + HOME_TIMEOUT
        while self.pose.mover.moving:
            self.wait(operation, until, "roll_call_home_timeout")
        if self.pose.mover.report["phase"] != "arrived":
            raise Interrupted("roll_call_home_failed")
        # Home, the robot nods without end (down to the lowest its head goes and back) until it is closed; the lamp
        # flashes and the robot's number is said meanwhile. Each poll renews the adapter's lease on all of it.
        self.watch(operation)
        self.update(operation, "nodding")
        self.adapter("nod", operation)
        self.adapter("signal", operation)
        until = time.monotonic() + LAMP_TIMEOUT
        while not self.alive(operation)["signaling"]:
            self.wait(operation, until, "roll_call_adapter_failed")
        self.update(operation, "answering")
        self.answer(operation)

    def answer(self, operation):
        """The robot's number said every SPEAK_INTERVAL, until the roll call is interrupted."""
        due = time.monotonic()
        while True:
            self.watch(operation)
            state = self.alive(operation)
            if not state["signaling"]:
                raise RuntimeError("roll call lost the lamp")
            now = time.monotonic()
            if now >= due:
                if not state["speaking"]:
                    self.adapter("speak", operation, text=operation["robot_id"] + "，我在")
                due = now + SPEAK_INTERVAL
            self.under_way.cancel.wait(POLL)

    def stop(self, operation, reason):
        self.update(operation, "stopping", reason)
        if self.pose.mover.moving:
            self.pose.mover.stop(reason)
        while True:
            try:
                stopped = self.adapter("stop", operation)["stopped"]
            except ADAPTER_ERRORS:
                stopped = False
            if stopped and not self.pose.mover.moving:
                self.update(operation, "closed" if reason == "stop" else "failed", reason)
                return
            unconfirmed = not stopped or self.pose.mover.report["reason"] == "not_stopped"
            if unconfirmed and self.under_way.current["phase"] != "stop_unconfirmed":
                self.update(operation, "stop_unconfirmed", reason)
            time.sleep(1.0)

    def serve(self):
        while True:
            self.wake.wait()
            self.wake.clear()
            operation = self.under_way.current
            try:
                if self.under_way.cancel.is_set():
                    raise Interrupted(self.under_way.reason)
                self.run(operation)
            except Interrupted as error:
                reason = str(error)
            except ADAPTER_ERRORS as error:
                print("roll call %s adapter error: %s" % (operation["request_id"], error), flush=True)
                reason = "roll_call_adapter_failed"
            self.stop(operation, reason)


class NoRollCall:
    """The roll call of a robot whose database does not open: it refuses every request, and everything else goes on."""

    def snapshot(self):
        return None

    def request(self, body):
        return 409, dict(reason="roll_call_unavailable")

    def serve(self):
        threading.Event().wait()


def open_roll_call(pose, station_refusal, path):
    """The roll call of ``pose``'s robot with its database ``path``."""
    try:
        return RollCall(pose, station_refusal, path, Adapter())
    except sqlite3.Error as error:
        print("roll call unavailable: %s" % error, flush=True)
        return NoRollCall()
