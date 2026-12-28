"""The S1U's power service (astribot/s1u/device/power.py): the vendor page's rules, the robot in use, the vendor's
ROS on the host, the Unix socket."""
import contextlib
import http.client
import json
import queue
import random
import socket
import subprocess
import sys
import threading
import time
import types
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "device"))
import camera_switch  # noqa: E402
import convergence  # noqa: E402
import desired_home  # noqa: E402
import host  # noqa: E402
import monitor  # noqa: E402
import power  # noqa: E402
import home_movement  # noqa: E402
import operator_commands  # noqa: E402
import pose as home_pose  # noqa: E402
import kube  # noqa: E402
import node_link  # noqa: E402
import power_service  # noqa: E402
import vendor_control  # noqa: E402
from robot import CLAIM, REPAIR, Node  # noqa: E402
from robots import pose_of, power_of  # noqa: E402

NONE = dict(kind="")  # the node tuner has spoken and no maintenance holds the robot


def test_the_state_and_the_vendor_pages_refusals():
    assert monitor.robot_state(None)["monitor"] is False
    on = monitor.robot_state(["12000000", "13000000"])
    assert on["powered"] and on["driver"] and on["ready"] and on["power_level"] == 0
    stop = monitor.robot_state(["12200100", "12000001"])
    assert stop["emergency_stop"] and stop["errors"] == ["12200100"] and not stop["driver"]
    assert monitor.robot_state(["12000000"], powered_off_s=3.0)["power_wait_s"] == 7.0
    assert monitor.refusal("power_on", monitor.robot_state(None)) == "vendor_monitor_down"
    assert monitor.refusal("power_on", monitor.robot_state(["12000000"], 3.0)) == "power_off_wait"
    assert monitor.refusal("power_off", on) == "driver_running"
    assert monitor.refusal("driver_on", monitor.robot_state([])) == "not_powered"
    assert monitor.refusal("restart", on) == ""  # a Run that uses the robot refuses nothing (user 12-10)


def test_the_codes_are_the_monitors_and_a_button_is_one_service_call(tmp_path):
    called = []
    service = power_of(lambda name, value: called.append((name, value)) or (True, "ok"), tmp_path)
    service.robot.monitor.receive("12000000,13000000")
    assert service.robot.monitor.state()["ready"]
    answer = service.robot.send("driver_off")
    assert answer == dict(sent="/astribot_system_monitor/driver_command", value=False, success=True, message="ok")
    assert called == [("/astribot_system_monitor/driver_command", False)]
    service.robot.monitor.codes_at = time.monotonic() - 2  # stale: the monitor is down
    assert service.robot.monitor.state()["monitor"] is False

    def failing(name, value):
        raise RuntimeError("service [/astribot_system_monitor/power_command] unavailable")

    service.robot.call = failing
    service.robot.monitor.receive("12000000")
    service.robot.desired.keep("off", "off")  # wanted off: the socket's own buttons may lower it
    status, body = service.act("power_off")
    assert status == 503 and "unavailable" in body["detail"]


def test_a_run_in_use_refuses_no_power_off(tmp_path, monkeypatch):
    monkeypatch.setattr(host, "IN_USE", tmp_path)
    service = power_of(lambda name, value: (True, ""), tmp_path)
    service.robot.monitor.receive("12000000")
    (tmp_path / "fleet-station").write_text("run 20261114\n")
    service.robot.desired.keep("off", "off")  # the desired state lets the robot be lowered
    status, body = service.act("power_off")  # a Run that uses the robot is no reason to refuse (user 12-10)
    assert status == 200 and body["sent"].endswith("power_command") and service.robot.monitor.powered_off_at is not None
    assert service.act("power_on")[1]["reason"] == "power_off_wait"


def test_a_mark_removed_while_it_is_read_is_gone(tmp_path, monkeypatch):
    (tmp_path / "fleet-station").write_text("run 20261114\n")
    listed = sorted(tmp_path.glob("*")) + [tmp_path / "fleet-session"]  # removed after the listing
    monkeypatch.setattr(host, "IN_USE", types.SimpleNamespace(glob=lambda pattern: listed))
    assert host.marks() == {"fleet-station": "run 20261114"}
    monkeypatch.setattr(host, "IN_USE", tmp_path / "in-use")  # no directory: nothing in use
    assert host.marks() == {}


def test_the_power_on_wait_counts_from_when_the_motors_are_seen_off(tmp_path, monkeypatch):
    clock = [100.0]
    monkeypatch.setattr(power.time, "monotonic", lambda: clock[0])
    service = power_of(lambda name, value: (True, ""), tmp_path)
    service.robot.monitor.receive("12000000")
    service.robot.send("power_off")
    clock[0] += 0.8  # the vendor cuts the motors after the call returned
    service.robot.monitor.receive("")
    clock[0] += 9.5
    service.robot.monitor.receive("")
    assert service.robot.monitor.state()["power_wait_s"] == 0.5


def test_shut_down_waits_for_the_runs_session_then_stops_the_driver_then_the_motors(tmp_path, monkeypatch):
    monkeypatch.setattr(host, "IN_USE", tmp_path)
    sent = []

    def call(name, value):
        sent.append((name, value))
        service.robot.monitor.receive("12000000" if "driver_command" in name else "")
        return True, ""

    service = power_of(call, tmp_path)
    service.robot.desired.keep("off", "off")
    service.robot.monitor.receive("12000000,13000000")
    (tmp_path / "s1u-device").write_text("a session is attached to the device layer\n")
    released = []  # the device layer ends the session of the Run the robot is taken from (its claim withheld)
    status, body = service.act("shut_down", sleep=lambda seconds: released or released.append((tmp_path / "s1u-device").unlink()))
    assert released
    assert status == 200 and not body["state"]["powered"] and service.robot.monitor.powered_off_at is not None
    assert sent == [("/astribot_system_monitor/driver_command", False), ("/astribot_system_monitor/power_command", False)]
    # Off already: nothing is sent.
    assert service.act("shut_down")[0] == 200 and len(sent) == 2


def test_bring_up_powers_waits_and_starts_the_driver(tmp_path, monkeypatch):
    codes = [["12000000"]]
    sent = []

    def call(name, value):
        sent.append((name, value))
        codes[0] = ["12000000", "13000000"] if "driver_command" in name else ["12000000"]
        return True, ""

    service = power_of(call, tmp_path)
    service.robot.monitor.receive("")  # the monitor publishes nothing powered

    def sleep(seconds):
        service.robot.monitor.receive(",".join(codes[0]))

    monkeypatch.setattr(power.time, "monotonic", __import__("itertools").count(0.0, 0.1).__next__)  # 0.1 s a look
    status, body = service.act("bring_up", sleep=sleep)
    assert status == 200 and body["state"]["ready"]
    assert sent == [("/astribot_system_monitor/power_command", True), ("/astribot_system_monitor/driver_command", True)]


def test_the_service_answers_on_its_unix_socket_only(tmp_path):
    service = power_of(lambda name, value: (True, ""), tmp_path)
    service.robot.desired.keep("powered", "powered")
    service.robot.monitor.receive("12000000,13000000")
    path = tmp_path / "s1u-power.sock"
    server = power_service.Server(str(path), power_service.handler(service))
    threading.Thread(target=server.serve_forever, daemon=True).start()

    class Connection(http.client.HTTPConnection):
        def connect(self):
            self.sock = socket.socket(socket.AF_UNIX)
            self.sock.connect(str(path))

    def call(method, url, body=None):
        connection = Connection("localhost")
        connection.request(method, url, body=json.dumps(body) if body else None,
                           headers={"X-Remote-User": "operator-1", "Content-Type": "application/json"})
        response = connection.getresponse()
        return response.status, json.loads(response.read())

    status, body = call("GET", "/power")
    assert status == 200 and body["ready"]
    assert (body["desired"], body["waiting"], body["station"], body["station_mark"]) == ("powered", "", None, None)
    mark = {"mark": "repair", "reason": "左臂异响", "by": "operator-1", "at": "2026-11-26T08:00:00Z"}
    service.convergence.waiting = "emergency stop"
    service.robot.node.labels = {"rlark.io/station": "S03", "rlark.io/station-mark": "repair"}
    service.robot.node.annotations = {"rlark.io/station-mark-set": json.dumps(mark)}
    body = call("GET", "/power")[1]
    assert (body["waiting"], body["station"], body["station_mark"]) == ("emergency stop", "S03", mark)
    service.robot.node.labels = {"rlark.io/station": "S03", "rlark.io/robot-place": "4-2"}
    assert call("GET", "/power")[1]["station"] == "4-2"
    service.robot.node.labels["rlark.io/place"] = "4-1"
    assert call("GET", "/power")[1]["station"] == "4-1"
    service.robot.node.labels = {}
    service.robot.node.annotations = {}  # the mark cleared, the Station taken off
    body = call("GET", "/power")[1]
    assert (body["station"], body["station_mark"], body["calling"]) == (None, None, False)
    # A call speaks unless the robot's calls are muted (the label), whatever called.
    service.robot.node.annotations = {"rlark.io/robot-call": "true"}
    assert call("GET", "/power")[1]["call_voice"]
    service.robot.node.labels = {"rlark.io/robot-call-mute": "true"}
    body = call("GET", "/power")[1]
    assert body["calling"] and not body["call_voice"]
    assert call("POST", "/power", {"action": "fly"})[0] == 400
    status, body = call("POST", "/power", {"action": "driver_off"})
    assert status == 200 and body["success"]
    server.shutdown()


def test_a_roll_call_waits_for_who_works_at_the_station_and_for_a_call(tmp_path):
    service = power_of(lambda name, value: (True, ""), tmp_path)
    assert service.roll_call_refusal() == ""
    service.robot.node.annotations = {"rlark.io/station-mark-set": "{}"}
    assert service.roll_call_refusal() == "station_unavailable"
    for call in ("true", "silent"):
        service.robot.node.annotations = {"rlark.io/robot-call": call}
        assert service.roll_call_refusal() == "locate_call_active"
    service.robot.node.annotations = {}
    service.robot.take(REPAIR, "driver")
    assert service.roll_call_refusal() == "station_unavailable"
    service.robot.give_back(REPAIR)
    service.repair.now.phase = "called"
    assert service.roll_call_refusal() == "locate_call_active"


AWAY = [[0.0] * 3, [0.1] * 4, [0.5] * 7, [0.0], [-0.5] * 7, [0.0], [0.2] * 2]
AT_HOME = [[0.0] * 3, [0.29, -0.58, 0.0, 0.0], vendor_control.HOME[:7], [0.0], vendor_control.HOME[7:14], [0.0], [0.0] * 2]


class Vendor:
    """The vendor's control process as its node_robot_control.py and astribot_client.py are: POST /msg and the WebSocket
    on one port; a movement starts after its collision check, a stop is taken back after 0.5 s and one that comes
    during the check is therefore forgotten."""

    def __init__(self):
        self.source, self.parts, self.sent, self.answers = "WEB", AWAY, [], {}
        self.target, self.check_seconds, self.step = AT_HOME, 0.0, 0.1
        self.obeys, self.stopped_until, self.movement, self.silent = True, 0.0, None, False
        vendor = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                message = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                vendor.sent.append(message["msg_id"])
                answer = vendor.answers.get(message["msg_id"], dict(suc=True))
                if callable(answer):
                    answer = answer()
                if answer["suc"] is True:
                    vendor.take(message)
                self.send_response(500 if answer["suc"] is None else 200)
                self.end_headers()
                with contextlib.suppress(OSError):
                    self.wfile.write(json.dumps(answer).encode())

            def do_GET(self):
                self.send_response(101)
                self.end_headers()
                with contextlib.suppress(OSError):
                    while not vendor.silent:
                        said = [dict(msg_id="control_source", data=dict(source=vendor.source))] if vendor.source else []
                        if vendor.parts:
                            said.insert(0, dict(msg_id="joint_position", data=dict(pos=vendor.parts)))
                        text = json.dumps(said).encode()
                        long = len(text) > 125
                        self.wfile.write(bytes([0x81, 126 if long else len(text)]) +
                                         (len(text).to_bytes(2, "big") if long else b"") + text)
                        time.sleep(0.02)
                    time.sleep(2.0)

            def log_message(self, *arguments):
                pass

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def take(self, message):
        if message["msg_id"] == "set_control_source":
            self.source = message["data"]["source"]
        elif message["msg_id"] == "pose_stop" and self.obeys:
            self.stopped_until = time.monotonic() + 0.5
        elif message["msg_id"] == "pose_running":
            assert message["data"] == dict(pose="home_pose")
            threading.Thread(target=self.move, daemon=True).start()

    def move(self):
        time.sleep(self.check_seconds)
        while time.monotonic() > self.stopped_until and self.parts and self.parts != self.target:
            self.parts = [[a + max(-self.step, min(self.step, b - a)) for a, b in zip(part, goal)]
                          for part, goal in zip(self.parts, self.target)]
            time.sleep(0.02)

    def count(self, message):
        return self.sent.count(message)


@pytest.fixture
def home(tmp_path, monkeypatch):
    """(power service, its Pose served on a thread, the vendor): ready to move, with short times."""
    for constant, path in dict(IN_USE="in-use", MAINTENANCE="maintenance", CLAIM_FILE="claim").items():
        monkeypatch.setattr(host, constant, tmp_path / path)
    (tmp_path / "in-use").mkdir()
    for name, value in dict(CODES_SECONDS=60.0, QUIET_SECONDS=0.0, PERMIT_SECONDS=0.6, MOVE_SECONDS=2.5,
                            UNMOVED_SECONDS=1.8).items():
        monkeypatch.setattr(next(module for module in (monitor, home_movement, home_pose) if hasattr(module, name)), name, value)
    vendor, service = Vendor(), power_of(lambda name, value: (True, ""), tmp_path)
    service.robot.monitor.receive("12000000,13000000")
    pose = service.pose = pose_of(service, vendor.server.server_address)
    threading.Thread(target=pose.serve, daemon=True).start()
    until(lambda: not pose.mover.moving)  # nothing to stop at its start
    vendor.sent.clear()
    monkeypatch.setattr(home_movement, "QUIET_SECONDS", 1.6)
    yield service, pose, vendor
    vendor.server.shutdown()


def until(check, seconds=8.0):
    end = time.monotonic() + seconds
    while not check():
        assert time.monotonic() < end
        time.sleep(0.01)


def press(pose):
    status, answer = pose.check()
    assert status == 200, answer
    assert pose.start(answer["before"]) == (202, dict(moving=True))


def ended(pose):
    until(lambda: not pose.mover.moving)
    return pose.mover.report["phase"], pose.mover.report["reason"]


def test_one_press_moves_the_robot_home_and_says_nothing_more_to_the_vendor(home):
    service, pose, vendor = home
    press(pose)
    assert pose.mover.report["phase"] == "moving" and pose.start(time.monotonic() + 1)[1]["reason"] == "moving"
    assert ended(pose) == ("arrived", "") and vendor.sent == ["pose_running"]
    press(pose)  # at home already
    assert ended(pose) == ("arrived", "") and vendor.sent == ["pose_running"] * 2
    assert pose.stop() and len(vendor.sent) == 2  # idle: nothing for the vendor
    assert pose.check()[1]["reason"] == "just_stopped"


def test_a_wanted_home_says_why_not_moves_by_itself_and_is_left_when_something_takes_the_robot(home, tmp_path, monkeypatch):
    service, pose, vendor = home
    monkeypatch.setattr(desired_home, "POSE_CHECK_SECONDS", 0.3)  # a robot at home is looked at as often as one away
    service.robot.changed.clear()
    service.robot.monitor.receive("12000000")  # the driver is down: it may not move, and says so
    pose.want("home.1796300000")
    until(lambda: (pose.home.state, pose.home.waiting) == ("waiting", "driver_not_running"))
    assert service.robot.changed.is_set()  # published at once
    service.robot.monitor.receive("12000000,13000000")
    until(lambda: pose.home.state == "home", 3.0)  # looked at again within a second, not POSE_CHECK_SECONDS
    assert pose.mover.report["phase"] == "arrived" and pose.home.waiting == ""
    # Taken over by external control (the user 12-03: so is a Run or a batch test): left until a later press.
    vendor.source = "VR"
    until(lambda: pose.home.state == "released")
    assert pose.home.waiting == "control_source: VR"
    vendor.source, vendor.parts = "WEB", AWAY
    pose.want("home.1796300000")
    time.sleep(1.0)
    assert pose.home.state == "released" and not pose.mover.moving and vendor.parts == AWAY
    pose.want("home.1796300100")  # pressed again
    until(lambda: pose.home.state == "home")
    (tmp_path / "claim").write_text("{}")
    until(lambda: (pose.home.state, pose.home.waiting) == ("released", "claimed"))


def test_a_press_found_at_the_services_start_takes_no_robot_a_run_holds(home, tmp_path):
    service, pose, vendor = home
    vendor.parts = AWAY
    (tmp_path / "claim").write_text('{"holder": "run-1"}')
    pose.want("home.1796300000")  # on the Node before this service started (an Addon rollout)
    until(lambda: (pose.home.state, pose.home.waiting) == ("released", "claimed"))
    assert "pose_running" not in vendor.sent
    pose.want("home.1796300100")  # a person's press now still takes it
    until(lambda: "pose_running" in vendor.sent)


def test_a_new_press_is_looked_at_at_once_and_not_held_behind_a_failed_movement(home, monkeypatch):
    service, pose, vendor = home
    monkeypatch.setattr(desired_home, "POSE_CHECK_SECONDS", 1000.0)
    monkeypatch.setattr(desired_home, "POSE_AWAY_SECONDS", 1000.0)
    pose.want("home.1796300000")
    until(lambda: pose.mover.moving, 1.0)
    vendor.step = 0.0  # it does not get there
    assert ended(pose) == ("failed", "not_arrived")
    assert (pose.home.state, pose.home.waiting) == ("away", "not_arrived") and pose.home.retry_after > time.monotonic() + 20
    vendor.step = 0.1
    until(lambda: time.monotonic() > pose.mover.quiet_until)
    pose.want("home.1796300100")
    until(lambda: pose.mover.moving, 1.0)
    assert ended(pose) == ("arrived", "") and pose.home.state == "home"


def test_only_a_movement_that_was_sent_or_a_program_that_keeps_the_control_holds_the_next_try_back(home, monkeypatch):
    service, pose, vendor = home
    monkeypatch.setattr(desired_home, "POSE_CHECK_SECONDS", 1000.0)
    monkeypatch.setattr(desired_home, "POSE_AWAY_SECONDS", 1000.0)  # looked at here, once the press is served
    vendor.source = "PC"
    vendor.answers = dict(set_control_source=dict(suc=False))  # refused before anything moved
    pose.want("home.1796300000")
    until(lambda: pose.mover.report["reason"] == "vendor_failed")
    assert ended(pose) == ("stopped", "vendor_failed") and "pose_running" not in vendor.sent
    assert (pose.home.state, pose.home.waiting) == ("waiting", "vendor_failed")
    assert time.monotonic() < pose.home.retry_after <= time.monotonic() + desired_home.POSE_CHECK_SECONDS  # not every look
    pose.home.retry_after = 0.0  # its POSE_CHECK_SECONDS are over
    vendor.answers = {}
    monkeypatch.setattr(vendor, "take", lambda message: None)  # a live SDK program keeps the control
    pose.seek_home()
    assert ended(pose) == ("stopped", "control_not_taken") and pose.home.state == "waiting"
    assert pose.home.retry_after > time.monotonic() + 20
    pose.seek_home()
    assert not pose.mover.moving and vendor.count("set_control_source") == 2


def test_a_press_made_while_a_movement_ran_is_not_held_behind_its_failure(home):
    service, pose, vendor = home
    pose.home.desired, pose.home.label, pose.mover.movement = True, "home.2", home_movement.Movement(press="home.1")
    pose.mover.movement.commanded = True
    pose.mover.end(types.SimpleNamespace(closed=False), "failed", "not_arrived")
    assert (pose.home.state, pose.home.retry_after) == ("away", 0.0)
    pose.mover.movement = home_movement.Movement(press="home.2")
    pose.mover.movement.commanded = True
    pose.mover.end(types.SimpleNamespace(closed=False), "failed", "not_arrived")
    assert pose.home.retry_after > time.monotonic() + desired_home.POSE_CHECK_SECONDS


def test_every_refusal_sends_the_vendor_nothing(home, tmp_path):
    service, pose, vendor = home

    def refused(reason):
        assert pose.check() == (409, dict(reason=reason, state=service.robot.monitor.state()))

    permit = pose.check()[1]["before"]
    service.robot.monitor.receive("12000000,13000000,15000000")
    assert pose.check()[0] == 200  # the teleoperation's driver alone moves nothing
    for codes, reason in (("12000000,12200100", "estop"), ("12000000,13200001", "fault: 13200001"),
                          ("11000000", "not_powered"), ("12000000", "driver_not_running"),
                          ("12000000,13000000,15010000", "teleoperation")):
        service.robot.monitor.receive(codes)
        refused(reason)
        assert pose.start(permit)[1]["reason"] == reason
    service.robot.monitor.codes_at = time.monotonic() - 100
    refused("vendor_monitor_down")
    service.robot.monitor.receive("12000000,13000000")
    service.robot.desired.keep("powered", "powered")
    refused("desired")
    service.robot.desired.keep("ready", "ready")
    service.restart.now = dict(phase="lowering")
    refused("restarting")
    service.restart.now = None
    service.robot.take(REPAIR, "driver")
    refused("repairing")
    service.robot.give_back(REPAIR)
    for path, text, reason in (("claim", '{"holder": "run-1"}', "claimed"), ("in-use/fleet", "a Run", "in_use"),
                               ("maintenance", json.dumps(dict(kind="host", why="reboot", until=time.time() + 60)),
                                "maintenance: reboot")):
        (tmp_path / path).write_text(text)
        refused(reason)
        assert pose.start(permit)[1]["reason"] == reason
        (tmp_path / path).unlink()
    # The Node's claim while its file is withheld (RLark took the robot for a maintenance's lease).
    service.robot.node.labels = {CLAIM: "run-1"}
    refused("claimed")
    service.robot.node.labels = {}
    for source in ("DARG", "WEB_DRAG", "JOYSTICK", "VR_CONTROL"):
        vendor.source = source
        refused("control_source: " + source)
    vendor.source = None
    refused("control_unknown")
    vendor.source, vendor.parts = "WEB", None
    refused("control_not_ready")
    vendor.parts = [[None] * 3] + AWAY[1:]  # a joint that is not measured
    refused("control_not_ready")
    vendor.parts = AWAY
    permit = pose.check()[1]["before"]
    time.sleep(0.7)
    assert pose.start(permit)[1]["reason"] == "expired" and vendor.sent == []
    vendor.source = "JOYSTICK"  # taken between the permit and the start
    assert pose.start(time.monotonic() + 1)[0] == 202
    assert ended(pose) == ("stopped", "control_source: JOYSTICK") and vendor.sent == []
    vendor.silent = True
    refused("control_unknown")


def test_a_start_the_vendor_did_not_confirm_is_stopped_and_failed(home, monkeypatch):
    service, pose, vendor = home
    monkeypatch.setattr(home_movement, "QUIET_SECONDS", 0.6)
    for answer in (dict(suc=False), dict(suc=None), lambda: time.sleep(1.2) or dict(suc=True)):
        vendor.answers = dict(pose_running=answer)
        vendor.sent.clear()
        press(pose)
        assert ended(pose) == ("failed", "vendor_failed")
        assert vendor.count("pose_running") == 1 and vendor.count("pose_stop") >= 2


def test_a_movement_a_blocked_vendor_runs_late_is_stopped_however_long_its_check_is(home):
    service, pose, vendor = home
    vendor.check_seconds, vendor.step = 1.2, 0.01
    blocked_until = time.monotonic() + 1.8

    def answer():
        time.sleep(max(0.0, blocked_until - time.monotonic()))
        return dict(suc=True)

    vendor.answers = dict(pose_running=answer, pose_stop=answer)
    press(pose)
    assert ended(pose) == ("failed", "vendor_failed")
    assert time.monotonic() > blocked_until + home_movement.QUIET_SECONDS
    time.sleep(0.3)
    assert vendor.parts == AWAY


def test_a_movement_whose_stops_the_vendor_does_not_take_is_not_stopped_until_it_takes_one(home):
    service, pose, vendor = home
    vendor.answers = dict(pose_running=dict(suc=False), pose_stop=dict(suc=None))
    press(pose)
    until(lambda: pose.mover.report["reason"] == "not_stopped")  # it lies still, for now
    assert pose.mover.moving and pose.check()[1]["reason"] == "moving"
    vendor.answers = {}
    assert ended(pose) == ("failed", "vendor_failed")


def test_control_is_taken_from_a_finished_program_and_lost_control_stops(home, monkeypatch):
    service, pose, vendor = home
    vendor.source = "PC"
    press(pose)
    assert ended(pose) == ("arrived", "") and vendor.sent == ["set_control_source", "pose_running"]
    vendor.source, vendor.parts, vendor.step = "PC", AWAY, 0.005
    vendor.answers = dict(set_control_source=dict(suc=False))
    press(pose)
    assert ended(pose) == ("stopped", "vendor_failed") and vendor.count("pose_running") == 1
    vendor.answers, vendor.source = {}, "WEB"
    for source, parts, reason in (("DARG", AWAY, "control_lost"), ("WEB", None, "joints_lost")):
        vendor.source, vendor.parts = "WEB", AWAY
        press(pose)
        until(lambda: "pose_running" in vendor.sent[-1:])
        time.sleep(0.2)
        vendor.source, vendor.parts = source, parts
        if not parts:  # with the driver running it is not known to have stopped
            until(lambda: pose.mover.report["reason"] == "not_stopped")
            vendor.parts = AWAY
        assert ended(pose) == ("stopped", reason)
        assert vendor.sent[-1] == "pose_stop"


def test_a_torso_that_is_still_to_move_is_not_home_and_what_does_not_arrive_is_failed(home):
    service, pose, vendor = home
    vendor.parts = [AT_HOME[0], [0.1] * 4] + AT_HOME[2:]
    vendor.check_seconds = 1.2  # at rest with the arms home for more than a second before it moves
    press(pose)
    time.sleep(1.15)
    assert pose.mover.moving
    assert ended(pose) == ("arrived", "") and vendor.parts == AT_HOME
    # The head comes to rest a little off HOME (its pitch 0.09 rad at home, 12-02): still arrived; an arm as far off is not.
    assert max(abs(a - b) / t for a, b, t in zip(vendor_control.HOME[:15] + [0.09], vendor_control.HOME, vendor_control.TOLERANCE)) < 1
    assert max(abs(a - b) / t for a, b, t in zip([vendor_control.HOME[0] + 0.09] + vendor_control.HOME[1:], vendor_control.HOME, vendor_control.TOLERANCE)) > 1
    vendor.parts, vendor.step = AWAY, 0.0
    press(pose)
    assert ended(pose) == ("failed", "not_arrived") and "pose_stop" in vendor.sent


def test_a_movement_that_starts_after_the_stop_is_stopped_again_and_one_that_is_not_stopped_is_said(home):
    service, pose, vendor = home
    vendor.check_seconds, vendor.step = 0.9, 0.01
    press(pose)
    until(lambda: vendor.sent)
    assert pose.stop()
    assert ended(pose) == ("stopped", "stop")
    assert vendor.parts == AWAY and vendor.count("pose_running") == 1  # its late movement was stopped too
    until(lambda: time.monotonic() > pose.mover.quiet_until)
    vendor.check_seconds, vendor.obeys = 0.0, False
    vendor.step, vendor.target = 0.004, [[a + 5.0 for a in part] for part in AWAY]
    press(pose)
    until(lambda: vendor.parts != AWAY)
    pose.stop()
    until(lambda: pose.mover.report["reason"] == "not_stopped")
    until(lambda: time.monotonic() > pose.mover.quiet_until + 0.5)
    # It is moving for all this service knows: nothing starts, and the stop button does what it says.
    assert pose.check()[1]["reason"] == "moving"
    stops = vendor.count("pose_stop")
    assert pose.stop() and vendor.count("pose_stop") > stops and pose.mover.report["reason"] == "not_stopped"
    until(lambda: vendor.count("pose_stop") >= stops + 3)
    service.robot.monitor.receive("12000000")  # a publication without its driver's codes: its joints are seen moving all the same
    time.sleep(1.5)
    assert pose.mover.moving and pose.mover.report["reason"] == "not_stopped"
    service.robot.monitor.receive("12000000,13000000")
    vendor.obeys = True
    assert pose.stop()
    assert ended(pose) == ("stopped", "stop")  # seen to lie still
    until(lambda: time.monotonic() > pose.mover.quiet_until)
    assert pose.check()[0] == 200


def test_a_roll_call_accepted_while_the_robot_is_being_halted_is_interrupted_too(home, monkeypatch):
    service, pose, vendor = home
    interrupt = pose.roll_call.interrupt

    def overtaken(why):
        interrupt(why)
        if not pose.mover.moving:
            pose.roll_call.current = dict(phase="homing")
            assert pose.begin(time.monotonic() + 1)[0] == 202

    monkeypatch.setattr(pose.roll_call, "interrupt", overtaken)
    pose.halt("driver_off")
    assert pose.roll_call.cancel.is_set() and pose.roll_call.reason == "driver_off"
    assert ended(pose) == ("stopped", "driver_off")


def test_a_robot_whose_joints_are_not_read_is_not_stopped_until_they_are_or_its_driver_is_gone(home):
    service, pose, vendor = home
    for clear in (lambda: setattr(vendor, "parts", AWAY), lambda: service.robot.monitor.receive("12000000")):
        vendor.step, vendor.parts = 0.005, AWAY
        service.robot.monitor.receive("12000000,13000000")
        press(pose)
        until(lambda: vendor.parts != AWAY)
        vendor.parts = None
        until(lambda: pose.mover.report["reason"] == "not_stopped")
        assert pose.mover.moving
        clear()
        assert ended(pose) == ("stopped", "joints_lost")
        until(lambda: time.monotonic() > pose.mover.quiet_until)


def test_a_run_that_takes_the_robot_stops_it_and_nothing_starts_after_its_bring_up(home, tmp_path):
    service, pose, vendor = home
    vendor.source, vendor.step = "PC", 0.005
    for delay in (0.0, 0.02, 0.05, 0.3):
        vendor.source = "PC"
        press(pose)
        time.sleep(delay)
        (tmp_path / "in-use" / "fleet").write_text("a Run")
        assert service.act("bring_up")[0] == 200
        started = [message for message in vendor.sent if message != "pose_stop"]
        ended(pose)
        assert [message for message in vendor.sent if message != "pose_stop"] == started
        (tmp_path / "in-use" / "fleet").unlink()
        until(lambda: time.monotonic() > pose.mover.quiet_until)


def test_a_press_takes_the_robot_from_its_run_once_and_gives_it_back(home, tmp_path, monkeypatch):
    """User 12-08: RLark is bound by no Run. A person's home press withholds the Run's claim from the device layer,
    moves once that session is released, and gives the claim back; a wanted home pressed anew does so once."""
    service, pose, vendor = home
    service.robot.node.labels = {CLAIM: "run-a"}
    service.robot.mirror()
    (tmp_path / "in-use" / "fleet-station").write_text("the Station serves Run run-a")
    device = tmp_path / "in-use" / "s1u-device"
    device.write_text("a session of Run run-a is attached to the device layer")
    vendor.source = "PC"
    assert pose.check()[1]["reason"] == "claimed"  # the Run's alone is no person's press
    status, permit = pose.check(take=True)
    assert status == 200 and pose.start(permit["before"], take=True) == (202, dict(moving=True))
    assert not (tmp_path / "claim").exists() and service.act("bring_up")[1]["reason"] == "taken"
    time.sleep(0.3)
    assert vendor.sent == [] and pose.mover.moving  # the Run's session is released first
    device.unlink()
    assert ended(pose) == ("arrived", "") and "pose_running" in vendor.sent
    assert json.loads((tmp_path / "claim").read_text()) == dict(holder="run-a")
    # A session that is not released in time (one stuck being admitted): the robot moves home all the same (user 12-10).
    monkeypatch.setattr(host, "RELEASE_SECONDS", 0.3)
    device.write_text("a session of Run run-a is being admitted to the device layer")
    vendor.sent.clear()
    status, permit = pose.check(take=True)
    assert pose.start(permit["before"], take=True)[0] == 202
    assert ended(pose) == ("arrived", "") and "pose_running" in vendor.sent and (tmp_path / "claim").exists()
    # Wanted home, pressed anew: home once, then the Run takes the robot over again.
    monkeypatch.setattr(desired_home, "POSE_CHECK_SECONDS", 0.3)
    device.unlink()
    vendor.parts, vendor.source = AWAY, "PC"
    pose.want("home.1796300000")
    until(lambda: pose.home.state == "home")
    until(lambda: (pose.home.state, pose.home.waiting) == ("released", "claimed"))


def test_a_person_lowers_a_robot_a_run_holds_and_the_run_is_kept_off_until_it_is_set_again(tmp_path, monkeypatch):
    """User 12-08: lowered at RLark while a Run holds the robot, its claim is withheld from the device layer, the driver
    stops once that session is released whatever else marks the robot in use, then the motors; through a restart of
    the service the Run brings nothing up until the robot is set again at RLark or another Run holds it."""
    monkeypatch.setattr(host, "CLAIM_FILE", tmp_path / "claim")
    service, vendor = robot(tmp_path, monkeypatch, "12000000,13000000")
    service.robot.node.labels = {CLAIM: "run-a"}
    service.convergence.step("ready.1", 0.0, NONE)
    assert json.loads((tmp_path / "claim").read_text()) == dict(holder="run-a")
    (tmp_path / "in-use" / "fleet-station").write_text("the Station serves Run run-a")
    device = tmp_path / "in-use" / "s1u-device"
    device.write_text("a session of Run run-a is attached to the device layer")
    service.convergence.step("off.2", 5.0, NONE)
    assert not (tmp_path / "claim").exists() and vendor.sent == []
    assert service.convergence.waiting == "driver_off waits for the device layer to release the Run's session"
    device.unlink()
    service.convergence.step("off.2", 6.0, NONE)
    service.convergence.step("off.2", 7.0, NONE)
    assert vendor.sent == [("driver_command", False), ("power_command", False)] and service.robot.monitor.summary() == "off"
    restarted = power_of(vendor, tmp_path)
    restarted.robot.node.labels = {CLAIM: "run-a"}
    restarted.robot.mirror()
    assert not (tmp_path / "claim").exists() and restarted.act("bring_up")[1]["reason"] == "taken"
    restarted.robot.node.labels = {CLAIM: "run-b"}
    restarted.robot.mirror()
    assert json.loads((tmp_path / "claim").read_text()) == dict(holder="run-b")
    restarted.robot.node.labels = {CLAIM: "run-a"}
    restarted.convergence.step("ready.3", 10.0, NONE)
    assert json.loads((tmp_path / "claim").read_text()) == dict(holder="run-a") and restarted.robot.desired.state == "ready"


def test_a_maintenance_takes_the_robot_from_the_run_that_holds_it_and_gives_it_back(tmp_path, monkeypatch):
    """User 12-10: the jump of the clock waits for no Run. Its lease withholds the Run's claim from the device layer,
    the driver stops once that session is released, and the claim is back once the lease ends."""
    monkeypatch.setattr(host, "CLAIM_FILE", tmp_path / "claim")
    service, vendor = robot(tmp_path, monkeypatch, "12000000,13000000")
    service.robot.node.labels = {CLAIM: "run-a"}
    service.convergence.step("ready.1", 0.0, NONE)
    device = tmp_path / "in-use" / "s1u-device"
    device.write_text("a session of Run run-a is attached to the device layer")
    lease = dict(kind="clock", of="clock", power="powered", why="jumping the clock", since=0, held=True)
    service.convergence.step("ready.1", 5.0, lease)
    assert not (tmp_path / "claim").exists() and vendor.sent == [] and service.act("bring_up")[0] == 409
    device.unlink()
    service.convergence.step("ready.1", 6.0, lease)
    assert vendor.sent == [("driver_command", False)] and service.robot.desired.state == "ready"
    service.convergence.step("ready.1", 7.0, NONE)
    assert json.loads((tmp_path / "claim").read_text()) == dict(holder="run-a")
    assert vendor.sent[-1] == ("driver_command", True)


@pytest.mark.parametrize("answer", [dict(suc=True), dict(suc=None)])
def test_the_robot_is_lowered_once_its_movement_stopped_and_sinks_in_peace(home, answer):
    service, pose, vendor = home
    vendor.step, vendor.answers = 0.005, dict(pose_stop=answer)
    called = []

    def call(name, value):
        called.append(vendor.count("pose_stop"))
        if len(called) == 2:  # the vendor answers before the driver is gone
            threading.Timer(0.4, service.robot.monitor.receive, ["12000000"]).start()
        return True, ""

    service.robot.call = call
    began = time.monotonic()
    service.robot.send("driver_off")  # nothing moves: at once
    assert time.monotonic() - began < 0.1 and vendor.sent == []
    press(pose)
    until(lambda: vendor.parts != AWAY)
    began = time.monotonic()
    service.robot.send("driver_off")
    assert called[1] >= 1 and time.monotonic() - began < 2.5  # it stopped first; a stop that fails holds nothing up
    assert ended(pose) == ("stopped", "driver_off") and not service.robot.monitor.state()["driver"]
    stops = vendor.count("pose_stop")
    assert stops > called[1]  # until the driver was gone
    service.robot.send("power_off")
    time.sleep(0.5)
    assert vendor.count("pose_stop") == stops


def test_a_movement_that_starts_after_a_failed_driver_off_is_stopped_all_the_same(home):
    service, pose, vendor = home
    service.robot.call = lambda name, value: (False, "busy")
    vendor.check_seconds, vendor.step = 1.3, 0.01
    press(pose)
    until(lambda: vendor.sent)
    service.robot.send("driver_off")
    assert ended(pose) == ("stopped", "driver_off") and vendor.parts == AWAY


def test_the_service_stops_what_moved_before_it_started_and_as_it_ends(home, monkeypatch):
    service, _, vendor = home
    vendor.step = 0.005
    vendor.take(dict(msg_id="pose_running", data=dict(pose="home_pose")))  # by a process that was killed
    pose = service.pose = pose_of(service, vendor.server.server_address)
    assert pose.check()[1]["reason"] == "moving" and pose.start(time.monotonic() + 1)[0] == 409
    threading.Thread(target=pose.serve, daemon=True).start()
    assert ended(pose) == ("stopped", "service_restarted") and vendor.parts != AT_HOME
    vendor.sent.clear()
    began = time.monotonic()
    pose.terminate()  # nothing moves
    assert time.monotonic() - began < 0.1 and vendor.sent == []
    until(lambda: time.monotonic() > pose.mover.quiet_until)
    vendor.parts, vendor.check_seconds = AWAY, 1.3  # its collision check outlasts the press by far
    press(pose)
    until(lambda: vendor.sent)
    pose.terminate()
    assert not pose.mover.moving and vendor.parts == AWAY
    until(lambda: time.monotonic() > pose.mover.quiet_until)
    press(pose)
    until(lambda: vendor.count("pose_running") == 2)
    vendor.answers = dict(pose_stop=lambda: time.sleep(2) or dict(suc=True))
    began = time.monotonic()
    pose.terminate()  # a vendor that does not answer holds the end up for no longer than that
    assert time.monotonic() - began < home_movement.QUIET_SECONDS + 3.2
    vendor.answers = {}
    ended(pose)


def test_nothing_starts_after_a_stop_however_they_interleave(tmp_path, monkeypatch):
    """Whenever the movement's thread sends or sleeps, a stop, a start or a start with an old permit comes between; the
    clock is a fake one, so the thread runs to its end in no time."""
    clock, dice = [1000.0], random.Random(20261201)
    stops, permits, started, wrong, accepted, serving = [], [], [], [], [0.0], [False]

    def between():
        choice = dice.random()
        if choice < 0.03:
            stops.append(clock[0])
            pose.stop()
        elif choice < 0.35:
            status, answer = pose.check()
            if status == 200:
                permits.append(clock[0])
        elif choice < 0.7 and permits:
            issued = dice.choice(permits[-3:])  # also one issued before a stop
            if pose.start(issued + home_pose.PERMIT_SECONDS)[0] == 202:
                accepted[0] = issued
                if not serving[0]:
                    serve()

    def serve():
        serving[0] = True
        pose.mover.run()
        serving[0] = False

    here = threading.current_thread()

    def sleep(seconds):
        if threading.current_thread() is not here:  # an earlier test's movement still ending: not on this clock
            return time.sleep(seconds)
        clock[0] += seconds * dice.random() * 2
        if serving[0]:
            between()

    class Feed:
        closed = False

        def __init__(self, address):
            self.source = dice.choice(["WEB", "PC"])
            self.frames = [(0.0, [0.0], 1.0)]

        def refusal(self):
            if serving[0]:
                between()
            return ""

        def still(self, seconds):
            return dice.random() < 0.8

    def tell(address, message, timeout):
        if message["msg_id"] != "pose_stop":
            started.append(clock[0])
            # A stop since the permit of this start was issued.
            wrong.extend(at for at in stops[-50:] if accepted[0] <= at <= clock[0])
            clock[0] += dice.random()
            between()
            if message["msg_id"] == "set_control_source":
                feeds[-1].source = "WEB"

    feeds = []
    service = power_of(lambda name, value: (True, ""), tmp_path)
    service.robot.monitor.receive("12000000,13000000")
    monkeypatch.setattr(home_movement, "Feed", lambda address: feeds.append(Feed(address)) or feeds[-1])
    monkeypatch.setattr(home_movement, "tell_vendor", tell)
    fake_time = types.SimpleNamespace(monotonic=lambda: clock[0], time=time.time, sleep=sleep, strftime=time.strftime)
    monkeypatch.setattr("robot.time", fake_time)
    monkeypatch.setattr(monitor, "time", fake_time)
    monkeypatch.setattr(home_pose, "time", fake_time)
    monkeypatch.setattr(home_movement, "time", fake_time)
    monkeypatch.setattr(kube, "say", lambda message: None)
    pose = service.pose = pose_of(service, None)
    monkeypatch.setattr(pose, "refusal", lambda take=False: "")
    monkeypatch.setattr(pose.mover, "refusal", lambda: "")
    pose.mover.moving = False
    while len(stops) < 2000:
        clock[0] += dice.random() * 3
        between()
    assert len(started) > 1000 and not wrong


class Robot:
    """The vendor's services as the robot answers them: the status codes follow each call, unless it is stuck."""

    def __init__(self, service=None):
        self.sent, self.stuck, self.service = [], False, service

    def __call__(self, name, value):
        action = (name.rsplit("/", 1)[1], value)
        self.sent.append(action)
        if not self.stuck:
            self.service.robot.monitor.receive({("power_command", True): "12000000", ("driver_command", True): "12000000,13000000",
                                  ("driver_command", False): "12000000"}.get(action, ""))
        return True, ""


def robot(tmp_path, monkeypatch, codes=""):
    monkeypatch.setattr(host, "IN_USE", tmp_path / "in-use")
    (tmp_path / "in-use").mkdir(exist_ok=True)
    monkeypatch.setattr(convergence, "CLOCK_FILE", tmp_path / "clock.json")
    monkeypatch.setattr(node_link, "STATE_FILE", tmp_path / "power-state")
    (tmp_path / "clock.json").write_text(json.dumps(dict(state="locked")))
    vendor = Robot()
    vendor.service = service = power_of(vendor, tmp_path)
    service.robot.monitor.receive(codes)
    return service, vendor


def test_a_robot_wanted_ready_is_brought_up_and_brought_back_when_its_driver_dies(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch)
    # A robot that just joined has no desired state on its Node: wanted ready. Powered, then started, one step each.
    service.convergence.step("", 0.0, NONE)
    service.convergence.step("", 5.0, NONE)
    assert vendor.sent == [("power_command", True), ("driver_command", True)] and service.robot.monitor.summary() == "ready"
    service.convergence.step("", 10.0, NONE)
    assert len(vendor.sent) == 2 and service.convergence.recovered == [] and service.convergence.waiting == ""
    # Its driver dies (or someone stops it at the vendor's page): started again, and the recovery is recorded.
    service.robot.monitor.receive("12000000")
    service.convergence.step("ready", 15.0, NONE)
    assert vendor.sent[-1] == ("driver_command", True) and service.robot.monitor.summary() == "ready"
    assert [(entry["action"], entry["was"]) for entry in service.convergence.recovered] == [("driver_on", "powered")]
    # One that fell again at once did not take: tried again 10 s after the first try, then 20 s, then 40 s.
    service.robot.monitor.receive("12000000")
    vendor.stuck = True
    for now in (15.2, 20.0, 24.9, 25.0, 44.0, 45.0, 84.0):
        service.convergence.step("ready", now, NONE)
    assert vendor.sent[3:] == [("driver_command", True)] * 2 and "does not take" in service.convergence.waiting  # at 25 s and 45 s
    # The codes it fell on are told beside the sentence, for as long as the next start waits.
    service.robot.monitor.last_errors = ["12244180"]
    service.convergence.step("ready", 84.5, NONE)
    told = json.loads(node_link.report(service, "ready", {})[1][node_link.ANNOTATION])
    assert told["last_errors"] == ["12244180"] and told["waiting"].endswith("last error codes 12244180")
    # Up for STEADY_SECONDS, its next end is a first one again.
    service.robot.monitor.receive("12000000,13000000")
    for now in (90.0, 90.0 + convergence.STEADY_SECONDS):
        service.convergence.step("ready", now, NONE)
    service.robot.monitor.receive("12000000")
    service.convergence.step("ready", 111.0, NONE)
    assert len(vendor.sent) == 6


def test_the_driver_waits_for_the_clock_to_lock_at_most_30_s_whoever_holds_the_robot(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch, "12000000")
    monkeypatch.setattr(host, "CLAIM_FILE", tmp_path / "claim")
    (tmp_path / "clock.json").unlink()  # the host's /run after a boot: not measured yet
    service.convergence.step("", 0.0, NONE)
    assert vendor.sent == [] and "not measured" in service.convergence.waiting
    (tmp_path / "clock.json").write_text(json.dumps(dict(state="slewing")))
    service.convergence.step("", 5.0, NONE)
    assert vendor.sent == [] and "slewing" in service.convergence.waiting
    (tmp_path / "clock.json").write_text(json.dumps(dict(state="locked")))  # jumped, its driver stopped
    service.convergence.step("", 6.0, NONE)
    assert vendor.sent == [("driver_command", True)]
    # A site that does not answer holds the driver no longer than CLOCK_WAIT_SECONDS.
    service, vendor = robot(tmp_path, monkeypatch, "12000000")
    (tmp_path / "clock.json").write_text(json.dumps(dict(state="unreachable")))
    service.convergence.step("", 0.0, NONE)
    service.convergence.step("", convergence.CLOCK_WAIT_SECONDS, NONE)
    assert vendor.sent == [("driver_command", True)]
    # A Run holds the robot: the driver waits all the same (RLark's work waits for no Run).
    service, vendor = robot(tmp_path, monkeypatch, "12000000")
    (tmp_path / "clock.json").write_text(json.dumps(dict(state="slewing")))
    (tmp_path / "claim").write_text("{}")
    service.convergence.step("", 0.0, NONE)
    assert vendor.sent == [] and "slewing" in service.convergence.waiting


def test_the_end_of_the_drivers_process_is_seen_at_once_and_the_driver_started_once_the_hardware_reported(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch, "12000000,13000000")
    clock = [100.0]
    monkeypatch.setattr(power.time, "monotonic", lambda: clock[0])
    service.robot.monitor.receive("12000000,13000000")
    service.robot.monitor.hardware((12000000,))
    service.convergence.step("ready", clock[0], NONE)
    # A process of this host's as the driver's: its end is told without the codes having changed.
    driver = subprocess.Popen(["sleep", "60"])
    monkeypatch.setattr(power.time, "sleep", lambda _: sys.exit())  # the driver is down: the thread is done

    def watch():
        with pytest.raises(SystemExit):
            power_service.watch_driver(service.robot.monitor, lambda: driver.pid)

    thread = threading.Thread(target=watch)
    thread.start()
    clock[0] = 200.0
    service.robot.monitor.receive("12000000,13000000")
    service.robot.changed.clear()
    driver.kill()
    thread.join(5.0)
    assert not thread.is_alive() and service.robot.changed.is_set() and not service.robot.monitor.state()["driver"] and service.robot.monitor.gone_at == 200.0
    # The monitor goes on saying the driver's last code for 0.8 s: it is not a driver's.
    clock[0] = 200.05
    service.robot.monitor.receive("12000000,13000000")
    service.robot.monitor.hardware((12000000,))  # it may have been on its way when the driver ended
    service.convergence.step("ready", clock[0], NONE)
    assert vendor.sent == [] and not service.robot.monitor.state()["driver"] and "has not reported" in service.convergence.waiting
    clock[0] = 200.11
    service.robot.monitor.hardware((12000000,))
    service.convergence.step("ready", clock[0], NONE)
    assert vendor.sent == [("driver_command", True)]
    # The emergency stop that ended it, or motors that lost their power, are reported instead: nothing is started.
    for codes in ("12200100", ""):
        service.robot.monitor.ended()
        vendor.sent.clear()
        clock[0] += 60.0
        service.robot.monitor.receive(codes)
        service.robot.monitor.hardware(tuple(int(code) for code in codes.split(",") if code))
        service.convergence.step("ready", clock[0], NONE)
        assert ("driver_command", True) not in vendor.sent


def test_the_drivers_process_is_that_of_the_node_publishing_its_codes(monkeypatch):
    class Master:
        def getSystemState(self, caller):
            return 1, "", [[["/other", ["/a"]], [power_service.DRIVER_TOPIC, ["/gone", "/driver"]]], [], []]

        def lookupNode(self, caller, name):
            return 1, "", name

    class Node:
        def __init__(self, uri):
            self.uri = uri

        def getPid(self, caller):
            if self.uri == "/gone":
                raise ConnectionRefusedError
            return 1, "", 434330

    monkeypatch.setattr(power_service, "ServerProxy", Node)
    assert power_service.driver_process(Master()) == 434330


def test_what_changes_is_acted_on_and_reported_at_once(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch, "12000000,13000000")
    written = queue.Queue()

    class Reply:
        close = staticmethod(lambda: None)

    monkeypatch.setenv("NODE_NAME", "s1u-114")
    monkeypatch.setattr(node_link.kube, "patch_node", lambda patch, timeout=10: written.put(patch["labels"][node_link.STATE]))
    monkeypatch.setattr(node_link, "vital", lambda target, *args: threading.Thread(target=target, args=args, daemon=True).start())
    monkeypatch.setattr(node_link, "maintenance", lambda: NONE)
    monkeypatch.setattr(node_link, "LOOK_SECONDS", 60.0)  # nothing is found by looking again
    monkeypatch.setattr(node_link, "watch", lambda service: None)
    service.robot.node.read, service.robot.node.labels = True, {node_link.WANTED: "ready.1"}


    def follow():
        with pytest.raises(SystemExit):
            node_link.follow(service)

    following = threading.Thread(target=follow)
    following.start()
    assert written.get(timeout=2) == "ready"
    service.robot.monitor.receive("12000000")  # its driver is down
    states = [written.get(timeout=2)]
    while states[-1] != "ready":
        states.append(written.get(timeout=2))
    assert vendor.sent == [("driver_command", True)]
    service.robot.changed.clear()
    service.robot.node.labels[node_link.WANTED] = "powered.2"
    service.robot.changed.set()  # what the watch does
    while written.get(timeout=2) != "powered":
        pass
    assert vendor.sent[1:] == [("driver_command", False)]
    monkeypatch.setattr(service.convergence, "step", lambda *_: sys.exit())
    service.robot.changed.set()
    following.join(2)


def test_a_step_held_up_by_a_sessions_bring_up_goes_by_what_the_robot_is_after_it(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch)
    monkeypatch.setattr(node_link, "vital", lambda target, *args: None)
    leases = []
    monkeypatch.setattr(node_link, "maintenance", lambda: leases.append(1) or NONE)
    monkeypatch.setattr(service.robot.changed, "wait", lambda pause: sys.exit())
    service.robot.node.read, service.robot.node.labels = True, {node_link.WANTED: "ready.1"}

    def follow():
        with pytest.raises(SystemExit):
            node_link.follow(service)

    following = threading.Thread(target=follow)
    with service.robot.lock:  # act("bring_up"), as it waits for the motors and the driver
        following.start()
        following.join(0.3)
        assert following.is_alive() and not leases
        service.robot.monitor.receive("12000000,13000000")
    following.join(2)
    assert not following.is_alive() and vendor.sent == []


def test_motors_that_lost_their_power_are_seen_by_the_hardwares_silence_and_a_stall_of_this_program_is_none(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch)
    for _ in range(3):
        service.robot.monitor.hardware((12000000,))
        service.robot.monitor.receive("12000000,13000000")
    for _ in range(monitor.MOTORS_PUBLICATIONS - 3):  # the first publications after a stall, before the hardware's
        service.robot.monitor.receive("12000000,13000000")
    service.robot.monitor.hardware((12000000,))
    service.robot.monitor.receive("12000000,13000000")
    assert service.robot.monitor.state()["powered"]
    for _ in range(monitor.MOTORS_PUBLICATIONS):  # 0.3 s of them, the hardware silent: the code is an old one
        service.robot.monitor.receive("12000000")
    assert not service.robot.monitor.state()["powered"]
    service.convergence.step("ready", 0.0, NONE)
    assert vendor.sent == [("power_command", True)]


def test_after_a_boot_the_motors_are_powered_once_the_hardwares_service_is_there(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch)
    there = []
    service.convergence.hardware_serves = lambda: bool(there)
    service.convergence.step("ready", 0.0, NONE)
    assert vendor.sent == [] and "hardware service" in service.convergence.waiting
    there.append(True)
    service.convergence.step("ready", 0.2, NONE)
    assert vendor.sent == [("power_command", True)]


def test_a_driver_that_hangs_is_stopped_and_started(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch, "12000000,13000000")
    service.robot.monitor.process = 4711
    service.convergence.step("ready", 0.0, NONE)
    service.robot.monitor.receive("12000000")  # it says nothing, and lives on: the vendor's start would be none
    service.convergence.step("ready", 1.0, NONE)
    service.convergence.step("ready", 1.2, NONE)
    assert vendor.sent == [("driver_command", False)] and "hangs" in service.convergence.waiting
    service.robot.monitor.ended()
    service.convergence.step("ready", 1.3, NONE)
    assert vendor.sent[1:] == [("driver_command", True)]


def test_a_robot_wanted_off_or_powered_is_left_alone_and_lowered_only_when_a_person_lowers_it(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch, "12000000,13000000")
    service.convergence.step("ready", 0.0, NONE)
    # A person stops the driver at RLark: the desired state is powered. The driver is stopped, the motors stay on.
    service.convergence.step("powered", 5.0, NONE)
    service.convergence.step("powered", 10.0, NONE)
    assert vendor.sent == [("driver_command", False)] and service.robot.monitor.summary() == "powered"
    # Powered off at RLark while a session is attached: it waits for its release, and says so; then the motors go off.
    (tmp_path / "in-use" / "s1u-device").write_text("a session is attached to the device layer\n")
    service.convergence.step("off", 15.0, NONE)
    assert len(vendor.sent) == 1 and service.convergence.waiting == "power_off waits for the device layer to release the Run's session"
    (tmp_path / "in-use" / "s1u-device").unlink()
    service.convergence.step("off", 20.0, NONE)
    service.convergence.step("off", 25.0, NONE)
    assert vendor.sent[-1] == ("power_command", False) and service.robot.monitor.summary() == "off"
    # Wanted off, it is left alone: nothing brings it up, through a restart of the service too, and someone who powers
    # it on at the vendor's page is not undone either.
    restarted = power_of(vendor, tmp_path)
    vendor.service = restarted
    restarted.robot.monitor.receive("")
    restarted.convergence.step("off", 30.0, NONE)
    restarted.robot.monitor.receive("12000000,13000000")
    restarted.convergence.step("off", 35.0, NONE)
    assert len(vendor.sent) == 2 and restarted.convergence.recovered == []
    # On the socket nobody lowers a robot below its desired state: that is lowered at RLark.
    assert restarted.act("driver_off")[0] == 200 and vendor.sent[-1] == ("driver_command", False)
    restarted.convergence.step("ready", 60.0, NONE)
    refused = restarted.act("shut_down")
    assert (refused[0], refused[1]["reason"], refused[1]["desired"]) == (409, "desired", "ready")


def test_a_robot_started_at_the_vendors_page_while_wanted_off_is_lowered_by_a_press_or_a_held_lease(tmp_path, monkeypatch):
    """Wanted off and started at the vendor's page since, a robot is left alone; a maintenance's held lease lowers it
    (its kubelet restart would wait for good), and so does a press of off again."""
    service, vendor = robot(tmp_path, monkeypatch)
    service.convergence.step("off.1", 0.0, NONE)
    service.robot.monitor.receive("12000000,13000000")
    service.convergence.step("off.1", 5.0, NONE)
    assert vendor.sent == [] and service.robot.monitor.summary() == "ready"
    lease = dict(kind="kubelet", of="kubelet a", power="powered", why="restarting kubelet", since=0, held=True)
    service.convergence.step("off.1", 10.0, lease)
    service.convergence.step("off.1", 15.0, lease)
    assert vendor.sent == [("driver_command", False), ("power_command", False)] and service.robot.monitor.summary() == "off"
    service.robot.monitor.receive("12000000,13000000")
    service.convergence.step("off.1", 20.0, NONE)
    assert len(vendor.sent) == 2
    service.convergence.step("off.2", 25.0, NONE)
    assert vendor.sent[2:] == [("driver_command", False)]


def test_an_emergency_stop_or_a_hardware_error_is_a_named_state_and_nothing_is_pulled_up_under_it(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch, "12200100")
    for now in (0.0, 5.0, 60.0):
        service.convergence.step("ready", now, NONE)
    assert vendor.sent == [] and service.robot.monitor.summary() == "estop" and service.convergence.waiting == "emergency stop"
    service.robot.monitor.receive("12200201")
    service.convergence.step("ready", 65.0, NONE)
    # An error code is a fault once it has held for FAULT_SECONDS: a flash of one is not.
    assert vendor.sent == [] and service.robot.monitor.summary() == "powered" and service.convergence.waiting == "errors 12200201"
    service.robot.monitor.errors_since -= monitor.FAULT_SECONDS
    assert service.robot.monitor.summary() == "fault"
    # Nor does it hold through an emergency stop: its time starts anew at the release.
    service.robot.monitor.receive("12200100,12200201")
    assert service.robot.monitor.summary() == "estop"
    service.robot.monitor.receive("12200201")
    assert service.robot.monitor.summary() == "powered"
    # Cleared, it converges.
    service.robot.monitor.receive("12000000")
    service.convergence.step("ready", 70.0, NONE)
    assert vendor.sent == [("driver_command", True)]


def test_a_robot_a_run_used_is_wanted_ready_from_then_on_until_it_is_set_again_at_rlark(tmp_path, monkeypatch):
    service, vendor = robot(tmp_path, monkeypatch)
    service.convergence.step("off.1794729000", 0.0, NONE)
    assert vendor.sent == [] and service.robot.desired.state == "off"
    # A Run uses it: the device layer brings it up for the session, whatever was desired.
    mark = tmp_path / "in-use" / "s1u-device"
    mark.write_text("a session is being admitted to the device layer\n")
    assert service.act("bring_up", sleep=lambda seconds: service.robot.monitor.receive(",".join(service.robot.monitor.codes)))[0] == 200
    service.convergence.step("off.1794729000", 5.0, NONE)
    assert service.robot.monitor.summary() == "ready" and service.robot.desired.state == "ready"
    # The Run ends: it stays wanted ready (nothing is lowered), and a driver that dies is brought back, through a
    # restart of the service too.
    mark.unlink()
    service.convergence.step("off.1794729000", 10.0, NONE)
    assert vendor.sent == [("power_command", True), ("driver_command", True)]
    restarted = power_of(vendor, tmp_path)
    vendor.service = restarted
    restarted.robot.monitor.receive("12000000")
    restarted.convergence.step("off.1794729000", 15.0, NONE)
    assert vendor.sent[-1] == ("driver_command", True) and restarted.robot.desired.state == "ready"
    # A person powers it off at RLark again (the same state, a new value): that is in force.
    for now in (20.0, 25.0, 30.0):
        restarted.convergence.step("off.1794729900", now, NONE)
    assert vendor.sent[-2:] == [("driver_command", False), ("power_command", False)] and restarted.robot.desired.state == "off"


def test_a_robot_whose_desired_state_was_never_read_is_left_as_it_is(tmp_path, monkeypatch):
    """A power service that starts while the API server is away, with nothing kept on the host, does not know what is
    wanted: it calls nothing, whatever the robot is, until the Node has been read."""
    service, vendor = robot(tmp_path, monkeypatch)
    for _ in range(3):
        node_link.converge(service, service.robot.desired.label)
    assert service.robot.desired.label is None and vendor.sent == [] and "has not been read" in service.convergence.waiting
    assert not (tmp_path / "power.json").exists()
    # Read: wanted off, and the robot is off already.
    service.convergence.step("off.1794737413", 5.0, NONE)
    assert vendor.sent == [] and service.robot.desired.state == "off" and service.convergence.waiting == ""
    # An operator's command that is not verified takes no step, and says so.
    service.robot.node.read = True
    node_link.converge(service, None)
    assert vendor.sent == [] and service.convergence.waiting == "the operator's power command is not verified"
    # A restart while the API server is away keeps what was read.
    restarted = power_of(vendor, tmp_path)
    restarted.convergence.step(restarted.robot.desired.label, 0.0, NONE)
    assert restarted.robot.desired.label == "off.1794737413" and vendor.sent == []


def test_a_maintenance_lowers_the_robot_keeps_sessions_off_and_ends_at_the_desired_state(tmp_path, monkeypatch):
    monkeypatch.setattr(host, "IN_USE", tmp_path / "in-use")
    monkeypatch.setattr(convergence, "CLOCK_FILE", tmp_path / "clock.json")
    (tmp_path / "clock.json").write_text(json.dumps(dict(state="locked")))
    monkeypatch.setattr(host, "MAINTENANCE", tmp_path / "maintenance")
    sent = []

    def call(name, value):
        sent.append((name.rsplit("/", 1)[1], value))
        codes = set(service.robot.monitor.codes)
        code = "13000000" if "driver" in name else "12000000"
        service.robot.monitor.receive(",".join(sorted(codes | {code} if value else codes - {code})))
        return True, ""

    service = power_of(call, tmp_path)
    service.robot.monitor.receive("")
    # A host that just booted: before the tuner's first word the robot is not brought up, a session may bring it up.
    assert host.maintenance() is None
    service.convergence.step("", 0.0, host.maintenance())
    assert sent == [] and service.convergence.waiting.startswith("the node tuner has not said yet")
    lease = dict(kind="host", of="host p1", power="off", why="restarting the robot for its node profile", since=0)
    (tmp_path / "maintenance").write_text(json.dumps(dict(kind="", until=time.time() + 600)))
    for now in (5.0, 10.0):
        service.convergence.step("", now, host.maintenance())
    assert sent == [("power_command", True), ("driver_command", True)] and service.robot.monitor.summary() == "ready"
    # A robot that is off under a lease asked for and not held (its restart is due) is not brought up.
    (tmp_path / "off").mkdir()
    off = power_of(lambda name, value: sent.append(("unexpected", name)) or (True, ""), tmp_path / "off")
    off.robot.monitor.receive("")
    off.convergence.step("", 0.0, dict(lease, held=False))
    assert off.robot.monitor.summary() == "off" and off.convergence.waiting.startswith("maintenance: ")
    # Asked for and not held yet: nothing is lowered, and nobody new is let on.
    (tmp_path / "maintenance").write_text(json.dumps(dict(lease, held=False, until=time.time() + 600)))
    service.convergence.step("", 15.0, host.maintenance())
    assert len(sent) == 2
    assert service.act("bring_up") == (409, dict(
        reason="maintenance: restarting the robot for its node profile", state=service.robot.monitor.state()))
    assert service.act("driver_on")[1]["reason"].startswith("maintenance")
    # Held: down to what the maintenance needs whatever marks the robot (a Run's Station that was refused), the
    # desired state as it was, on the Node and on the host.
    (tmp_path / "maintenance").write_text(json.dumps(dict(lease, held=True, until=time.time() + 600)))
    (tmp_path / "in-use").mkdir()
    (tmp_path / "in-use/fleet-station").write_text("the Station serves Run 20261116\n")
    for now in (20.0, 25.0, 30.0, 35.0):
        service.convergence.step("", now, host.maintenance())
    assert sent[2:] == [("driver_command", False), ("power_command", False)] and service.robot.monitor.summary() == "off"
    assert service.robot.desired.state == "ready" and json.loads((tmp_path / "power.json").read_text())["desired"] == "ready"
    assert service.convergence.waiting == "maintenance: restarting the robot for its node profile"
    # The host restarted (no lease file, the kept state read again): up only after the tuner's word, and that is no
    # recovery.
    (tmp_path / "maintenance").unlink()
    (tmp_path / "in-use/fleet-station").unlink()
    restarted = power_of(call, tmp_path)
    restarted.robot.monitor.receive("")
    service = restarted
    restarted.convergence.step("", 0.0, host.maintenance())
    assert len(sent) == 4
    (tmp_path / "maintenance").write_text(json.dumps(dict(kind="", until=time.time() + 600)))
    for now in (5.0, 10.0, 15.0):
        restarted.convergence.step("", now, host.maintenance())
    assert sent[4:] == [("power_command", True), ("driver_command", True)] and restarted.convergence.recovered == []
    # kubelet's restart stops the driver only; a lease its tuner no longer renews is over.
    kubelet = dict(kind="kubelet", of="kubelet p1", power="powered", why="restarting kubelet for its node profile", since=0)
    (tmp_path / "maintenance").write_text(json.dumps(dict(kubelet, held=True, until=time.time() + 600)))
    for now in (20.0, 25.0):
        restarted.convergence.step("", now, host.maintenance())
    assert sent[6:] == [("driver_command", False)] and restarted.robot.monitor.summary() == "powered"
    (tmp_path / "maintenance").write_text(json.dumps(dict(kubelet, held=True, until=time.time() - 1)))
    assert host.maintenance() == dict(kind="")
    for now in (30.0, 35.0):
        restarted.convergence.step("", now, host.maintenance())
    assert sent[7:] == [("driver_command", True)] and restarted.robot.monitor.summary() == "ready"
    # A robot a person powered off is not raised by a maintenance's end.
    for now in (40.0, 45.0, 50.0):
        restarted.convergence.step("off.1794729000", now, host.maintenance())
    assert restarted.robot.monitor.summary() == "off"
    count = len(sent)
    (tmp_path / "maintenance").write_text(json.dumps(dict(lease, held=True, until=time.time() + 600)))
    restarted.convergence.step("off.1794729000", 55.0, host.maintenance())
    (tmp_path / "maintenance").write_text(json.dumps(dict(kind="", until=time.time() + 600)))
    for now in (60.0, 65.0):
        restarted.convergence.step("off.1794729000", now, host.maintenance())
    assert len(sent) == count and restarted.robot.monitor.summary() == "off" and restarted.robot.desired.state == "off"


def test_the_motors_go_off_no_sooner_than_the_models_seconds_after_the_driver_was_last_seen(tmp_path, monkeypatch):
    """User 11-16: the driver first, under which the arms sink slowly, and the power five seconds later. Every way to
    off: the socket's button, shut_down, a lowered desired state, a maintenance."""
    monkeypatch.setattr(host, "IN_USE", tmp_path / "in-use")
    clock = [1000.0]
    monkeypatch.setattr(power.time, "monotonic", lambda: clock[0])
    sent = []

    def call(name, value):
        sent.append((name.rsplit("/", 1)[1], value, clock[0]))
        codes = set(service.robot.monitor.codes)
        code = "13000000" if "driver" in name else "12000000"
        service.robot.monitor.receive(",".join(sorted(codes | {code} if value else codes - {code})))
        return True, ""

    def tick(seconds):  # the monitor publishes on, the clock goes
        clock[0] += seconds
        service.robot.monitor.receive(",".join(service.robot.monitor.codes))

    service = power_of(call, tmp_path, driver_stop_seconds=5.0)
    service.robot.monitor.receive("12000000,13000000")
    # A lowered desired state: the driver, then nothing for five seconds, then the motors.
    service.convergence.step("ready", clock[0], NONE)
    for _ in range(4):
        tick(1.5)
        service.convergence.step("off", clock[0], NONE)
    assert [step[:2] for step in sent] == [("driver_command", False)] and service.convergence.waiting.startswith("power_off ")
    # Read in between, the robot is powered (what the Node's power-state says), never ready straight to off.
    assert service.robot.monitor.state()["driver_stop_wait_s"] == 0.5 and service.robot.monitor.summary() == "powered"
    tick(1.5)
    service.convergence.step("off", clock[0], NONE)
    assert sent[-1][:2] == ("power_command", False) and sent[-1][2] - sent[0][2] >= 5.0
    # The socket's power-off button within the five seconds is refused.
    service.robot.monitor.receive("12000000,13000000")
    service.robot.desired.keep("off", "off")
    tick(1.0)
    service.robot.monitor.receive("12000000")
    tick(2.0)
    assert service.act("power_off")[1]["reason"] == "driver_stop_wait"
    tick(3.0)  # five seconds since the driver's codes were last seen
    assert service.act("power_off")[0] == 200
    # shut_down waits the seconds out itself.
    service.robot.monitor.receive("12000000,13000000")
    sent.clear()
    status, body = service.act("shut_down", sleep=tick)
    assert status == 200 and [step[:2] for step in sent] == [("driver_command", False), ("power_command", False)]
    assert sent[1][2] - sent[0][2] >= 5.0
    # A maintenance's lowering is no exception.
    monkeypatch.setattr(host, "MAINTENANCE", tmp_path / "maintenance")
    service.robot.monitor.receive("12000000,13000000")
    service.robot.desired.keep("ready", "ready")
    sent.clear()
    lease = dict(kind="host", power="off", why="restarting the robot for its node profile", held=True)
    for _ in range(5):
        service.convergence.step("ready", clock[0], lease)
        tick(1.5)
    assert [step[:2] for step in sent] == [("driver_command", False), ("power_command", False)] and sent[1][2] - sent[0][2] >= 5.0


def test_a_silent_monitor_is_no_lowered_robot(tmp_path, monkeypatch):
    monkeypatch.setattr(host, "IN_USE", tmp_path / "in-use")
    clock, silent, sent = [1000.0], [], []
    monkeypatch.setattr(power.time, "monotonic", lambda: clock[0])

    def call(name, value):
        sent.append((name.rsplit("/", 1)[1], clock[0]))
        silent[:] = [clock[0] + 2.0]  # the monitor stops publishing for 2 s as each step is asked for
        codes = {"driver_command": "12000000", "power_command": ""}[sent[-1][0]]
        published[:] = [codes]
        return True, ""

    def tick(seconds):
        clock[0] += seconds
        if clock[0] >= silent[0]:
            service.robot.monitor.receive(published[0])

    published = ["12000000,13000000"]
    service = power_of(call, tmp_path, driver_stop_seconds=5.0)
    service.robot.monitor.receive(published[0])
    clock[0] += 1.0  # silent already when the lowering begins: no step is left out for it
    assert not service.robot.monitor.state()["monitor"]
    service.robot.lower(True, tick)
    assert [name for name, _ in sent] == ["driver_command", "power_command"]
    assert clock[0] - sent[1][1] >= 2.0 and service.robot.monitor.state()["monitor"] and not service.robot.monitor.state()["powered"]
    # One that stays silent never reads lowered: a repair does not go on to restart the robot.
    clock[0] += 1.0
    with pytest.raises(monitor.NotReached, match="not reported stopped"):
        service.robot.lower(True, lambda seconds: clock.__setitem__(0, clock[0] + seconds))


def test_the_claim_file_follows_the_watched_nodes_label_and_stays_while_the_api_server_is_away(tmp_path, monkeypatch):
    monkeypatch.setattr(host, "CLAIM_FILE", tmp_path / "claim")
    monkeypatch.setenv("NODE_NAME", "s1u-03-x86")
    service = power_of(lambda name, value: (True, ""), tmp_path)
    seen, files, asked, changed = service.robot.node, [], [], service.robot.changed

    def claim():
        return json.loads((tmp_path / "claim").read_text()) if (tmp_path / "claim").exists() else None

    def told(*events):
        """One watch as the API server streams it: each event, then the claim file as that event left it."""
        for kind, labels in events:
            yield json.dumps(dict(type=kind, object=dict(metadata=dict(labels=labels, uid="member-uid")))).encode() + b"\n"
            files.append(claim())

    # A watch that tells the Node, a watch error and a change; the API server away; a watch that tells no claim.
    watches = iter([told(("ADDED", {CLAIM: "run-a", node_link.WANTED: "off"}), ("ERROR", {}),
                         ("MODIFIED", {CLAIM: "run-b"})), OSError("away"), told(("ADDED", {}))])

    def request(method, path, body=None, timeout=10):
        asked.append((path, timeout))
        reply = next(watches)  # the last watch is over: StopIteration ends watch()
        if isinstance(reply, OSError):
            raise reply
        return contextlib.nullcontext(reply)

    monkeypatch.setattr(node_link.kube, "request", request)
    monkeypatch.setattr(node_link.kube.time, "sleep", lambda _: files.append(claim()))
    with pytest.raises(RuntimeError):
        node_link.watch(service.robot)
    assert changed.is_set() and files == [dict(holder="run-a"), dict(holder="run-a"), dict(holder="run-b"), dict(holder="run-b"), None]
    assert asked[0] == ("/api/v1/nodes?watch=true&fieldSelector=metadata.name%3Ds1u-03-x86&timeoutSeconds=30", 35)
    assert seen == Node(read=True, metadata=dict(labels={}, uid="member-uid"))


def test_a_failed_watch_is_tried_again_soon_and_less_often_while_it_keeps_failing(tmp_path, monkeypatch):
    monkeypatch.setattr(host, "CLAIM_FILE", tmp_path / "claim")
    monkeypatch.setenv("NODE_NAME", "s1u-03-x86")
    told = [json.dumps(dict(type="ADDED", object=dict(metadata=dict(labels={}, uid="u")))).encode() + b"\n"]
    watches = iter([OSError("no route"), OSError("reset"), OSError("reset"), told, OSError("reset")])

    def request(method, path, body=None, timeout=10):
        reply = next(watches)
        if isinstance(reply, OSError):
            raise reply
        return contextlib.nullcontext(reply)

    slept = []
    monkeypatch.setattr(node_link.kube, "request", request)
    monkeypatch.setattr(node_link.kube.time, "sleep", slept.append)
    with pytest.raises(RuntimeError):
        node_link.watch(power_of(lambda name, value: (True, ""), tmp_path).robot)
    assert slept == [0.5, 1.0, 2.0, 0.5]


def test_a_restart_the_holder_asked_for_lowers_and_raises_the_robot_once_with_its_desired_state_untouched(tmp_path, monkeypatch):
    """C1: the driver stopped, the arms let sink, for level power the motors off for the vendor's 10 s, then ready;
    only for the claim holder whose Run every mark names and with no session on the device layer; each id once, also
    when an older one is written again and across a restart of the service."""
    monkeypatch.setattr(host, "IN_USE", tmp_path / "in-use")
    monkeypatch.setattr(host, "CLAIM_FILE", tmp_path / "claim")
    monkeypatch.setattr(host, "MAINTENANCE", tmp_path / "maintenance")
    (tmp_path / "in-use").mkdir()
    (tmp_path / "claim").write_text(json.dumps(dict(holder="run_a")))
    (tmp_path / "maintenance").write_text(json.dumps(dict(kind="", until=0)))
    clock = [1000.0]
    monkeypatch.setattr(power.time, "monotonic", lambda: clock[0])
    sent = []

    def call(name, value):
        sent.append((name.rsplit("/", 1)[1], value, clock[0]))
        codes = set(service.robot.monitor.codes)
        if "power" in name:
            codes = {"12000000"} if value else set()
        else:
            codes = codes | {"13000000"} if value else codes - {"13000000"}
        service.robot.monitor.receive(",".join(sorted(codes)))
        return True, ""

    def tick(seconds):
        clock[0] += seconds
        service.robot.monitor.receive(",".join(service.robot.monitor.codes))

    service = power_of(call, tmp_path, driver_stop_seconds=5.0)
    service.robot.node.labels = {CLAIM: "run_a"}
    service.robot.monitor.receive("12000000,13000000")
    service.convergence.step("ready", clock[0], NONE)
    run = dict(id="20", level="power", holder="run_a")

    def restart(request):
        started = []
        monkeypatch.setattr(threading, "Thread", lambda target, args, daemon: started.append((target, args)) or
                            type("T", (), {"start": lambda self: None})())
        service.restart.ask(request, sleep=tick)
        for target, args in started:
            target(*args)
        return bool(started)

    # Another Run's mark, or another holder: refused with the reason, nothing sent.
    (tmp_path / "in-use" / "fleet-station").write_text("the Station serves Run run_a")
    (tmp_path / "in-use" / "s1u-device").write_text("a session of Run run_a-b is attached to the device layer")
    assert restart(run) and service.restart.now["phase"] == "failed" and "s1u-device" in service.restart.now["error"] and not sent
    assert not restart(run)  # the same id is not run again
    (tmp_path / "in-use" / "s1u-device").write_text("a session of Run run_a is attached to the device layer")
    assert restart(dict(run, id="21", holder="run_b")) and "held by run_a" in service.restart.now["error"] and not sent
    # The holder's own session still attached: its policy may be running, so nothing is cut under it.
    assert restart(dict(run, id="21")) and "s1u-device" in service.restart.now["error"] and not sent
    # Another Run's observation is not the holder's.
    (tmp_path / "in-use" / "s1u-device").write_text("an observation of Run run_b is attached to the device layer\n")
    assert restart(dict(run, id="21b")) and "s1u-device" in service.restart.now["error"] and not sent
    # The holder's own observation moves nothing: the restart lowers the arms under it.
    (tmp_path / "in-use" / "s1u-device").write_text("an observation of Run run_a is attached to the device layer\n")
    assert restart(dict(run, id="21c")) and service.restart.now["phase"] == "done", service.restart.now
    sent.clear()
    (tmp_path / "in-use" / "s1u-device").unlink()
    # A step of the repair pipeline drives the robot: nothing is sent beside it.
    service.robot.takers[REPAIR] = "power"
    assert restart(dict(run, id="21d")) and service.restart.now["error"] == "repair power under way" and not sent
    service.robot.give_back(REPAIR)
    # The holder's power restart: driver off, 5 s for the arms, motors off, 10 s, then up to ready.
    assert restart(dict(run, id="22"))
    assert service.restart.now["phase"] == "done" and service.restart.now["error"] == "", service.restart.now
    names = [(step[0], step[1]) for step in sent]
    assert names == [("driver_command", False), ("power_command", False), ("power_command", True), ("driver_command", True)]
    assert sent[1][2] - sent[0][2] >= 5.0 and sent[2][2] - sent[1][2] >= monitor.POWER_OFF_SECONDS
    assert service.robot.desired.state == "ready" and service.robot.monitor.state()["ready"]
    # A driver restart leaves the motors on.
    sent.clear()
    assert restart(dict(run, id="23", level="driver")) and service.restart.now["phase"] == "done"
    assert [(step[0], step[1]) for step in sent] == [("driver_command", False), ("driver_command", True)]
    # The service restarted after a restart ended: the kept record says it ran, so it is not run again.
    fresh = power_of(call, tmp_path, driver_stop_seconds=5.0)
    sent.clear()
    started = []
    monkeypatch.setattr(threading, "Thread", lambda target, args, daemon: started.append(target) or
                        type("T", (), {"start": lambda self: None})())
    fresh.restart.ask(dict(run, id="23", level="driver"))
    assert fresh.restart.now["phase"] == "done" and not started
    # An older request written again after a newer one is not run again either.
    fresh.restart.ask(dict(run, id="22"))
    assert fresh.restart.now["id"] == "23" and not started
    # While a restart runs, the convergence waits and presses are refused.
    service.restart.ask(dict(run, id="24"))
    service.convergence.step("ready", clock[0], NONE)
    assert service.convergence.waiting == "restart 24: lowering" and service.act("driver_on")[1]["reason"] == "restarting"
    # The service restarted during it: its kept record reads failed and the request is not run again.
    fresh = power_of(call, tmp_path, driver_stop_seconds=5.0)
    fresh.restart.ask(dict(run, id="24"))
    assert fresh.restart.now["phase"] == "failed" and "restarted during it" in fresh.restart.now["error"] and len(started) == 1


def test_the_camera_drivers_stop_and_start_are_one_at_a_time(tmp_path, monkeypatch):
    monkeypatch.setattr(camera_switch, "LOCK", tmp_path / "driver-switch.lock")
    entered = threading.Event()

    def other():
        with camera_switch.camera_switching():
            entered.set()

    with camera_switch.camera_switching():
        threading.Thread(target=other, daemon=True).start()
        assert not entered.wait(0.2)  # a start waits for the restart under way
    assert entered.wait(2.0)


def test_operator_power_only_changes_current_node_and_respects_newer_legacy_intent(monkeypatch):
    monkeypatch.setattr(power.time, "time", lambda: 20.0)
    labels = {
        kube.OPERATOR_PREFIX + "power": "off.19000",
        kube.OPERATOR_PREFIX + "power-uid": "original",
    }
    assert operator_commands.newer_power(dict(uid="original", labels=labels), "ready.18000") == "off.19000"
    assert operator_commands.newer_power(dict(uid="replacement", labels=labels), "ready.18000") == "ready.18000"
    assert operator_commands.newer_power(dict(uid="original", labels=labels), "ready.20000") == "ready.20000"
    assert operator_commands.newer_power(dict(uid="original", labels={}), None) is None  # a fresh robot before its Node was read


def test_operator_power_rechecks_uid_before_convergence(monkeypatch):
    monkeypatch.setenv("NODE_NAME", "fixture")
    monkeypatch.setattr(power.time, "time", lambda: 20.0)
    labels = {
        "rlark.io/robot-model": "s1u",
        node_link.WANTED: "ready.18000",
        kube.OPERATOR_PREFIX + "power": "off.19000",
        kube.OPERATOR_PREFIX + "power-uid": "original",
    }
    watched = {"uid": "original", "labels": dict(labels)}
    live = {"uid": "replacement", "labels": dict(labels)}
    monkeypatch.setattr(node_link.kube, "node_metadata", lambda timeout=10: live)
    assert operator_commands.verified_power(watched, "ready.18000", None) is None
    live["uid"] = "original"
    assert operator_commands.verified_power(watched, "ready.18000", None) == "off.19000"
    live["labels"]["rlark.io/robot-holder"] = "vendor"
    assert operator_commands.verified_power(watched, "ready.18000", ("original", "ready.18000")) is None
    # Verified once: followed without another read, the API server away or not, until the vendor holds the robot.
    monkeypatch.setattr(node_link.kube, "node_metadata", lambda timeout=10: pytest.fail("read again"))
    verified = ("original", "off.19000")
    assert operator_commands.verified_power(watched, "ready.18000", verified) == "off.19000"
    watched["labels"]["rlark.io/robot-holder"] = "vendor"
    assert operator_commands.verified_power(watched, "ready.18000", verified) is None


def test_operator_pose_checks_uid_and_claims_once_even_with_stale_watch(monkeypatch):
    monkeypatch.setenv("NODE_NAME", "fixture")
    monkeypatch.setattr(operator_commands.time, "time", lambda: 20.0)
    labels = {
        "rlark.io/robot-model": "s1u",
        kube.OPERATOR_PREFIX + "pose": "stop.19000",
        kube.OPERATOR_PREFIX + "pose-uid": "original",
    }
    live = {"uid": "replacement", "resourceVersion": "9", "labels": labels, "annotations": {}}
    calls = []

    class Pose:
        def stop(self):
            calls.append("stop")

    def patch_node(patch, timeout=10):
        assert timeout == 3
        assert patch["uid"] == live["uid"]
        assert patch["resourceVersion"] == live["resourceVersion"]
        live["annotations"].update(patch["annotations"])

    monkeypatch.setattr(node_link.kube, "patch_node", patch_node)
    operator_commands.stop_pose(Pose(), live)
    assert not calls
    live["uid"] = "original"
    operator_commands.stop_pose(Pose(), live)
    operator_commands.stop_pose(Pose(), live)
    assert calls == ["stop"]
    assert live["annotations"][operator_commands.OPERATOR_POSE_HANDLED] == "stop.19000"


def test_operator_hold_starts_once_and_requires_fresh_renewal(monkeypatch):
    monkeypatch.setenv("NODE_NAME", "fixture")
    wall = [1800000000.0]
    tick = [60.0]
    monkeypatch.setattr(operator_commands.time, "time", lambda: wall[0])
    monkeypatch.setattr(home_pose.time, "time", lambda: wall[0])
    monkeypatch.setattr(home_pose.time, "monotonic", lambda: tick[0])
    labels = {"rlark.io/robot-model": "s1u", kube.OPERATOR_PREFIX + "hold-uid": "current"}
    md = dict(uid="current", labels=labels, resourceVersion="6", annotations={})
    calls = []

    def patch_node(patch, timeout=10):
        assert timeout == 1
        assert patch["uid"] == "current" and patch["resourceVersion"] == "6"
        md["annotations"].update(patch["annotations"])

    class Pose:
        mover = home_movement.Mover(None, None, None, lambda: "")
        hold = home_pose.Pose.hold

        def check(self, take=False):
            return 200, {"before": 90}

        def start(self, before, held, take=False):
            calls.append(held.request)
            self.mover.movement = home_movement.Movement(held)
            return 202, {}

    monkeypatch.setattr(node_link.kube, "patch_node", patch_node)
    pose = Pose()
    pose.mover.quiet_until = 0
    labels[kube.OPERATOR_PREFIX + "hold"] = "gesture.1800000000000.1800000003000"
    operator_commands.hold(pose, md)
    assert calls == ["gesture"] and pose.mover.unwanted() == ""
    tick[0] += 1
    operator_commands.hold(pose, md)
    assert pose.mover.movement.hold.deadline == 63
    wall[0] += 1
    labels[kube.OPERATOR_PREFIX + "hold"] = "gesture.1800000001000.1800000004000"
    operator_commands.hold(pose, md)
    assert pose.mover.movement.hold.deadline == 64
    labels[kube.OPERATOR_PREFIX + "hold"] = "gesture.1800000000000.1800000004000"
    operator_commands.hold(pose, md)
    assert pose.mover.movement.hold.deadline == 64
    tick[0] = 64.1
    assert pose.mover.unwanted() == "operator_hold_expired"
    operator_commands.hold(pose, md)
    assert pose.mover.movement.hold.deadline == 0
    pose.mover.movement = home_movement.Movement()
    operator_commands.hold(pose, md)
    assert calls == ["gesture"]
