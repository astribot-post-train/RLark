"""Coordinate one S1U roll call through Home and a node-local hardware adapter."""

import http.client
import json
import math
from pathlib import Path
import re
import socket
import sqlite3
import stat
import threading
import time
import uuid

from node_link import CALL
from repair import STATION_MARK

ADAPTER = Path("/host/roll-call.sock")
SPEAK_INTERVAL = 5.0
POLL = 0.25
HOME_TIMEOUT = 15.0
LAMP_TIMEOUT = 2.0
ACTIVE = ("homing", "nodding", "answering", "stopping", "stop_unconfirmed")
ADAPTER_ERRORS = (RuntimeError, ValueError, OSError, http.client.HTTPException)
ROBOT_ID = re.compile(r"[A-Za-z0-9]+(?:[-_][A-Za-z0-9]+)*", re.ASCII)


def is_uuid4(text):
    try:
        return str(uuid.UUID(text, version=4)) == text
    except (TypeError, ValueError, AttributeError):
        return False


class UnixConnection(http.client.HTTPConnection):
    def __init__(self, path):
        super().__init__("localhost", timeout=0.75)
        self.path = str(path)

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.path)


class Adapter:
    """The device layer's roll-call socket: its nod, lamp and voice."""

    def __init__(self, path=ADAPTER):
        self.path = path

    def available(self):
        try:
            info = self.path.lstat()
            return stat.S_ISSOCK(info.st_mode) and info.st_uid == 0 and not info.st_mode & 0o077
        except OSError:
            return False

    def __call__(self, action, operation, **fields):
        connection = UnixConnection(self.path)
        try:
            connection.request("POST", "/roll-call/v1", json.dumps(dict(
                action=action, request_id=operation["request_id"], node_uid=operation["node_uid"], **fields)),
                {"Content-Type": "application/json"})
            response = connection.getresponse()
            if response.status != 200:
                raise RuntimeError("roll_call_adapter_refused")
            return json.loads(response.read())
        finally:
            connection.close()


class Interrupted(Exception):
    """The roll call under way ends, for the reason it holds."""


class RollCall:
    """One roll call at a time, each request's outcome kept in the database ``path``: a request seen again is answered from
    there, never run again, and one this service was stopped under is stopped at its next start."""

    def __init__(self, pose, path, adapter):
        self.pose, self.adapter = pose, adapter
        self.lock = threading.Lock()
        self.cancel, self.wake = threading.Event(), threading.Event()
        self.reason = ""
        self.permit = None
        self.db = sqlite3.connect(str(path), check_same_thread=False)
        self.db.row_factory = sqlite3.Row
        with self.db:
            self.db.execute("""CREATE TABLE IF NOT EXISTS operations (
                request_id TEXT NOT NULL, node_uid TEXT NOT NULL, phase TEXT NOT NULL, reason TEXT NOT NULL,
                PRIMARY KEY (request_id, node_uid)
            )""")
        slots = ", ".join("?" for _ in ACTIVE)
        last = self.db.execute("SELECT * FROM operations ORDER BY (phase IN (" + slots + ")) DESC, rowid DESC LIMIT 1",
                               ACTIVE).fetchone()
        self.current = dict(last) if last is not None else {}
        if self.active():
            self.reason = "stop" if self.current["reason"] == "stop" else "service_restarted"
            self.cancel.set()
            self.wake.set()

    def active(self):
        return self.current.get("phase") in ACTIVE

    def snapshot(self):
        return dict(self.current, available=self.adapter.available())

    def interrupt(self, reason):
        # Pose's stop path must never wait for a device command or contend with its worker.
        if self.active():
            self.reason = reason
            self.cancel.set()

    def update(self, operation, phase, reason=""):
        updated = dict(operation, phase=phase, reason=reason)
        with self.db:
            self.db.execute("""INSERT INTO operations (request_id, node_uid, phase, reason)
                VALUES (:request_id, :node_uid, :phase, :reason)
                ON CONFLICT(request_id, node_uid) DO UPDATE SET phase=excluded.phase, reason=excluded.reason""", updated)
        self.current = updated
        self.pose.power.changed.set()

    def find(self, operation):
        previous = self.db.execute("SELECT * FROM operations WHERE request_id=? AND node_uid=?",
                                   (operation["request_id"], operation["node_uid"])).fetchone()
        return dict(previous) if previous is not None else None

    def refusal(self, operation, robot_id=None):
        seen = self.pose.power.node
        labels, annotations = seen.get("labels", {}), seen.get("annotations", {})
        if seen.get("uid") != operation["node_uid"]:
            return "robot_identity_changed"
        if labels.get("rlark.io/robot-holder") != "rlark":
            return "held_by_vendor"
        if robot_id is not None and labels.get("rlark.io/robot-id") != robot_id:
            return "robot_identity_changed"
        if annotations.get(STATION_MARK) or self.pose.power.repairing:
            return "station_unavailable"
        if annotations.get(CALL) in ("true", "silent") or self.pose.power.repair.calling():
            return "locate_call_active"
        return self.pose.refusal(take=True)  # a person's roll call takes the robot from its Run

    def request(self, body):
        """A person's request, its request_id a UUID v4 (empty: a status of the last one)."""
        action = body.get("action")
        operation = {name: body.get(name) for name in ("request_id", "node_uid")}
        of_the_last = action == "roll_call_status" and operation["request_id"] == ""
        if not (operation["node_uid"] and isinstance(operation["node_uid"], str)
                and (of_the_last or is_uuid4(operation["request_id"]))):
            return 400, dict(reason="invalid_roll_call_request")
        if self.pose.power.node.get("uid") != operation["node_uid"]:
            return 409, dict(reason="robot_identity_changed")
        if action == "roll_call_status":
            return self.status(operation)
        if action == "roll_call_stop":
            return self.ask_to_stop(operation)
        robot_id = body.get("robot_id")
        if not isinstance(robot_id, str) or len(robot_id) > 63 or not ROBOT_ID.fullmatch(robot_id):  # it is said aloud
            return 409, dict(reason="missing_robot_id")
        if action == "roll_call_check":
            return self.check(operation, robot_id)
        before = body.get("before")
        if type(before) not in (float, int) or not math.isfinite(before):
            return 400, dict(reason="invalid_roll_call_permit")
        return self.start(operation, robot_id, before)

    def status(self, operation):
        with self.lock:
            found = self.find(operation) if operation["request_id"] else self.snapshot()
        if not found or found.get("node_uid", operation["node_uid"]) != operation["node_uid"]:
            return 404, dict(reason="roll_call_not_found")
        return 200, found

    def check(self, operation, robot_id):
        """Whether a roll call may start; the permit for start is this request's alone, until its ``before``."""
        with self.lock:
            previous = self.find(operation)
            if previous:
                return 200, previous
            if self.active():
                return 409, dict(reason="roll_call_busy")
        refused = self.refusal(operation, robot_id)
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
            previous = self.find(operation)
            if previous:
                return 200, previous
            if self.permit != (operation, robot_id, before) or time.monotonic() >= before:
                return 409, dict(reason="expired")
            self.permit = None
            refused = "roll_call_busy" if self.active() else self.refusal(operation, robot_id)
            if refused:
                return 409, dict(reason=refused)
            if not self.adapter.available():
                return 409, dict(reason="roll_call_unavailable")
            self.reason = ""
            self.cancel.clear()
            operation = dict(operation, robot_id=robot_id)
            self.update(operation, "homing")
            status, answer = self.pose.start(before, roll_call=True, take=True)
            if status != 202:
                self.update(operation, "failed", answer["reason"])
                return status, self.current
            self.wake.set()
            return 202, self.current

    def ask_to_stop(self, operation):
        with self.lock:
            previous = self.find(operation)
            if previous and previous["phase"] not in ACTIVE:
                return 200, previous
            if any(self.current.get(name) != operation[name] for name in operation):
                # A stop may overtake the start. Remember it without replacing the active operation.
                with self.db:
                    self.db.execute("""INSERT OR IGNORE INTO operations
                        VALUES (:request_id, :node_uid, 'closed', 'stop')""", operation)
                return 200, dict(operation, phase="closed", reason="stop")
            self.interrupt("stop")
            if self.current["phase"] not in ("stopping", "stop_unconfirmed"):
                self.update(self.current, "stopping", "stop")
            return 202, self.current

    def watch(self, operation):
        if self.cancel.is_set():
            raise Interrupted(self.reason)
        refused = self.refusal(operation, operation["robot_id"])
        if refused:
            raise Interrupted(refused)

    def phase(self, operation, phase, reason=""):
        with self.lock:
            self.update(operation, phase, reason)

    def alive(self, operation):
        state = self.adapter("status", operation)
        if not state["nodding"]:
            raise RuntimeError("roll call lost its nod")
        return state

    def wait(self, operation, until, late):
        """One POLL of a wait that must end by ``until``, else the roll call fails for ``late``."""
        if self.cancel.wait(POLL) or time.monotonic() >= until:
            raise Interrupted(self.reason or late)
        self.watch(operation)

    def run(self, operation):
        until = time.monotonic() + HOME_TIMEOUT
        while self.pose.moving:
            self.wait(operation, until, "roll_call_home_timeout")
        if self.pose.report["phase"] != "arrived":
            raise Interrupted("roll_call_home_failed")
        # Home, the robot nods without end (down to the lowest its head goes and back) until it is closed; the lamp
        # flashes and the robot's number is said meanwhile. Each poll renews the adapter's lease on all of it.
        self.watch(operation)
        self.phase(operation, "nodding")
        self.adapter("nod", operation)
        self.adapter("signal", operation)
        until = time.monotonic() + LAMP_TIMEOUT
        while not self.alive(operation)["signaling"]:
            self.wait(operation, until, "roll_call_adapter_failed")
        self.phase(operation, "answering")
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
                    self.watch(operation)
                    self.adapter("speak", operation, text=operation["robot_id"] + "，我在")
                due = now + SPEAK_INTERVAL
            self.cancel.wait(POLL)

    def stop(self, operation, reason):
        self.phase(operation, "stopping", reason)
        if self.pose.moving:
            self.pose.stop(reason, cancel_roll_call=False)
        while True:
            try:
                stopped = self.adapter("stop", operation)["stopped"]
            except ADAPTER_ERRORS:
                stopped = False
            if stopped and not self.pose.moving:
                self.phase(operation, "closed" if reason == "stop" else "failed", reason)
                return
            if not stopped or (self.pose.report or {}).get("reason") == "not_stopped":
                if self.current["phase"] != "stop_unconfirmed":
                    self.phase(operation, "stop_unconfirmed", reason)
            time.sleep(1.0)

    def serve(self):
        while True:
            self.wake.wait()
            self.wake.clear()
            operation = self.current
            try:
                if self.cancel.is_set():
                    raise Interrupted(self.reason)
                self.run(operation)
            except Interrupted as error:
                reason = str(error)
            except ADAPTER_ERRORS as error:
                print("roll call %s adapter error: %s" % (operation["request_id"], error), flush=True)
                reason = "roll_call_adapter_failed"
            self.stop(operation, reason)


class NoRollCall:
    """The roll call of a robot whose database does not open: it refuses every request, and everything else goes on."""

    def __init__(self, pose):
        pass

    def active(self):
        return False

    def interrupt(self, reason):
        pass

    def snapshot(self):
        return None

    def request(self, body):
        return 409, dict(reason="roll_call_unavailable")

    def serve(self):
        threading.Event().wait()


def open_roll_call(pose, path):
    """The roll call of ``pose``'s robot with its database ``path``."""
    try:
        return RollCall(pose, path, Adapter())
    except sqlite3.Error as error:
        print("roll call unavailable: %s" % error, flush=True)
        return NoRollCall(pose)
