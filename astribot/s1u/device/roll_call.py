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

ADAPTER = Path("/host/roll-call.sock")
SPEAK_INTERVAL = 5.0
POLL = 0.25
STEP_TIMEOUT = 8.0
HOME_TIMEOUT = 15.0
ACTIVE = ("homing", "nodding", "turning_wrist", "answering", "stopping", "stop_unconfirmed")
ROBOT_ID = re.compile(r"[A-Za-z0-9]+(?:[-_][A-Za-z0-9]+)*", re.ASCII)


class UnixConnection(http.client.HTTPConnection):
    def __init__(self, path):
        super().__init__("localhost", timeout=0.75)
        self.path = str(path)

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.path)


class Adapter:
    def __init__(self, path=ADAPTER):
        self.path = path

    def available(self):
        try:
            info = self.path.lstat()
            return stat.S_ISSOCK(info.st_mode) and info.st_uid == 0 and not info.st_mode & 0o077
        except OSError:
            return False

    def __call__(self, action, operation, **fields):
        if not self.available():
            raise RuntimeError("roll_call_unavailable")
        connection = UnixConnection(self.path)
        try:
            connection.request("POST", "/roll-call/v1", json.dumps(dict(
                action=action, request_id=operation["request_id"], node_uid=operation["node_uid"], **fields)),
                {"Content-Type": "application/json"})
            response = connection.getresponse()
            payload = json.loads(response.read(4097))
            if response.status != 200 or not isinstance(payload, dict) or payload.get("ok") is not True:
                raise RuntimeError("roll_call_adapter_refused")
            return payload
        finally:
            connection.close()


class Interrupted(Exception):
    pass


def terminal(phase):
    return phase not in ACTIVE


class RollCall:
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
        labels = seen.get("labels", {})
        if seen.get("uid") != operation["node_uid"]:
            return "robot_identity_changed"
        if labels.get("rlark.io/robot-holder") != "rlark":
            return "held_by_vendor"
        if robot_id is not None and labels.get("rlark.io/robot-id") != robot_id:
            return "robot_identity_changed"
        annotations = seen.get("annotations", {})
        if annotations.get("rlark.io/station-mark-set"):
            return "station_unavailable"
        if self.pose.power.repairing:
            return "station_unavailable"
        if annotations.get("rlark.io/robot-call") in ("true", "silent") or (
            self.pose.power.repair and self.pose.power.repair.calling()
        ):
            return "locate_call_active"
        return self.pose.refusal()

    def request(self, body):
        action = body.get("action")
        operation = {name: body.get(name) for name in ("request_id", "node_uid")}
        request_id, uid = operation.values()
        try:
            valid_id = str(uuid.UUID(request_id, version=4)) == request_id
        except (TypeError, ValueError, AttributeError):
            valid_id = False
        if not isinstance(uid, str) or not uid or (not valid_id and not (
            action == "roll_call_status" and request_id == ""
        )):
            return 400, dict(reason="invalid_roll_call_request")
        if self.pose.power.node.get("uid") != uid:
            return 409, dict(reason="robot_identity_changed")
        if action in ("roll_call_stop", "roll_call_status"):
            return self.read_or_stop(action, operation)

        robot_id = body.get("robot_id")
        if not isinstance(robot_id, str) or len(robot_id) > 63 or not ROBOT_ID.fullmatch(robot_id):
            return 409, dict(reason="missing_robot_id")
        with self.lock:
            previous = self.find(operation)
            if previous:
                return 200, previous
            if self.active():
                return 409, dict(reason="roll_call_busy")
        if action == "roll_call_check":
            refused = self.refusal(operation, robot_id)
            if refused:
                return 409, dict(reason=refused)
            try:
                ready = self.adapter("check", operation, text=robot_id + "，我在")
                if ready.get("ready") is not True:
                    return 409, dict(reason="roll_call_unavailable")
            except (RuntimeError, ValueError, OSError, http.client.HTTPException):
                return 409, dict(reason="roll_call_unavailable")
            status, answer = self.pose.check()
            if status == 200:
                with self.lock:
                    self.permit = (request_id, uid, robot_id, answer["before"])
            return status, answer

        before = body.get("before")
        if type(before) not in (float, int) or not math.isfinite(before):
            return 400, dict(reason="invalid_roll_call_permit")
        with self.lock:
            previous = self.find(operation)
            if previous:
                return 200, previous
            if self.permit != (request_id, uid, robot_id, before) or time.monotonic() >= before:
                return 409, dict(reason="expired")
            self.permit = None
            refused = "roll_call_busy" if self.active() else self.refusal(operation, robot_id)
            if refused:
                return 409, dict(reason=refused)
            if not self.adapter.available():
                return 409, dict(reason="roll_call_unavailable")
            self.reason = ""
            self.cancel.clear()
            operation["robot_id"] = robot_id
            self.update(operation, "homing")
            status, answer = self.pose.start(before, roll_call=True)
            if status != 202:
                self.update(operation, "failed", answer["reason"])
                return status, self.current
            self.wake.set()
            return 202, self.current

    def read_or_stop(self, action, operation):
        with self.lock:
            uid, request_id = operation["node_uid"], operation["request_id"]
            previous = self.find(operation) if request_id else self.snapshot()
            if action == "roll_call_status":
                return (200, previous) if previous and previous.get("node_uid", uid) == uid else (
                    404, dict(reason="roll_call_not_found"))
            if previous and terminal(previous["phase"]):
                return 200, previous
            if (self.current.get("request_id"), self.current.get("node_uid")) != (request_id, uid):
                # A stop may overtake the start. Remember it without replacing the active operation.
                with self.db:
                    self.db.execute("INSERT OR IGNORE INTO operations VALUES (?, ?, 'closed', 'stop')", (request_id, uid))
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

    def step(self, operation, action, phase):
        self.watch(operation)
        self.phase(operation, phase)
        self.watch(operation)
        state = self.adapter(action, operation)
        until = time.monotonic() + STEP_TIMEOUT
        while state.get("done") is not True:
            if self.cancel.wait(POLL) or time.monotonic() >= until:
                raise Interrupted(self.reason or "roll_call_motion_timeout")
            self.watch(operation)
            state = self.adapter("status", operation, step=action)

    def run(self, operation):
        until = time.monotonic() + HOME_TIMEOUT
        while self.pose.moving:
            if self.cancel.wait(POLL) or time.monotonic() >= until:
                raise Interrupted(self.reason or "roll_call_home_timeout")
            self.watch(operation)
        if not self.pose.report or self.pose.report["phase"] != "arrived":
            raise Interrupted("roll_call_home_failed")

        self.step(operation, "nod", "nodding")
        self.step(operation, "wrist", "turning_wrist")
        self.watch(operation)
        self.adapter("signal", operation)
        until = time.monotonic() + 2.0
        while not self.adapter("status", operation, step="signal").get("signaling"):
            if self.cancel.wait(POLL) or time.monotonic() >= until:
                raise Interrupted(self.reason or "roll_call_adapter_failed")
            self.watch(operation)
        self.phase(operation, "answering")
        due = time.monotonic()
        while True:
            self.watch(operation)
            state = self.adapter("status", operation, step="signal")
            if state.get("signaling") is not True or type(state.get("speaking")) is not bool:
                raise RuntimeError("roll call lost the lamp or speaker")
            now = time.monotonic()
            if now >= due:
                if state.get("speaking") is False:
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
                stopped = self.adapter("stop", operation).get("stopped") is True
            except (RuntimeError, ValueError, OSError, http.client.HTTPException):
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
            except (RuntimeError, ValueError, OSError, http.client.HTTPException) as error:
                print("roll call %s adapter error: %s" % (operation["request_id"], error), flush=True)
                reason = "roll_call_adapter_failed"
            self.stop(operation, reason)
