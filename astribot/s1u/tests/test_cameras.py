"""The robot's camera service (astribot/s1u/device/cameras.py): a body's views, what each camera is, the ladder that
brings cameras back, what the Node is told, the HTTP it serves."""
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing, contextmanager
import http.client
import json
import queue
import struct
import subprocess
import sys
import threading
import time
from http.server import ThreadingHTTPServer
from xmlrpc.server import SimpleXMLRPCServer
from pathlib import Path
from types import SimpleNamespace

import cv2
import numpy
import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "device"))
import cameras  # noqa: E402
import camera_frames  # noqa: E402
import camera_orin  # noqa: E402
import camera_reasons  # noqa: E402
import camera_recovery  # noqa: E402
import camera_rtsp  # noqa: E402

BODIES = json.loads((Path(__file__).resolve().parents[1] / "tuner/bodies.json").read_text())


def message(colour=(200, 30, 30), size=(640, 360)):
    """A serialized sensor_msgs/CompressedImage of one colour (RGB), as the vendor's compressed topic carries it."""
    jpeg = cv2.imencode(".jpg", numpy.full((size[1], size[0], 3), colour[::-1], numpy.uint8))[1].tobytes()
    return wrap(jpeg), jpeg


def wrap(jpeg):
    frame = b"head_rgbd_color_optical_frame"
    return (struct.pack("<3I", 7, 1795000000, 5) + struct.pack("<I", len(frame)) + frame + struct.pack("<I", 4) + b"jpeg"
            + struct.pack("<I", len(jpeg)) + jpeg)


def test_capture_timestamp_is_taken_from_the_matching_ros_frame():
    raw = wrap(b"test jpeg")
    wall = 1795000000.050
    camera = cameras.Cameras(["head"], clock=lambda: 10, wall=lambda: wall)
    camera.receive("head", raw)
    jpeg, _, _, capture = camera.next("head", None)
    assert jpeg == b"test jpeg"
    assert capture == pytest.approx(1795000000000, abs=0.001)
    assert camera_frames.capture_time_ms(raw, (wall + 6) * 1000) is None
    assert camera_frames.capture_time_ms(raw, (wall - 1) * 1000) is None
    assert camera_frames.capture_time_ms(bytes(16), wall * 1000) is None


class Robot:
    """A body's cameras under a clock of the test's, with the ladder's doings recorded."""

    def __init__(self, tmp_path, body="s1u"):
        self.now, self.restarts, self.events, self.fails = 0.0, [], [], None
        self.cameras = cameras.Cameras(BODIES[body], clock=lambda: self.now)
        self.recovery = cameras.Recovery(self.cameras, self.restart, tmp_path, lambda *event: self.events.append(event),
                                         wall=lambda: 1795000000.0 + self.now)
        self.sending = set(self.cameras.views)
        self.rate = dict.fromkeys(self.cameras.views, 30)

    def restart(self):
        if self.fails:
            raise RuntimeError(self.fails)
        self.restarts.append(self.now)

    def run(self, seconds):
        """``seconds`` of the service's loop, the cameras that send sending at their rates."""
        for _ in range(int(seconds)):
            self.now += 1.0
            for view in self.sending:
                for _ in range(self.rate[view]):
                    self.cameras.receive(view, bytes(12))
            self.cameras.sample(self.now)
            self.recovery.tick(self.now)

    def said(self):
        return cameras.report(self.cameras, self.recovery, self.now, self.recovery.ladder.wall)


def test_the_views_are_four_in_the_walls_order_and_a_body_has_its_own():
    assert camera_orin.VIEWS == ("head", "torso", "wrist_left", "wrist_right")
    assert cameras.VENDOR == {"head": "head_rgbd", "torso": "torso_rgbd", "wrist_left": "left_wrist_rgbd",
                              "wrist_right": "right_wrist_rgbd"}
    assert cameras.Cameras(BODIES["s1u"]).views == camera_orin.VIEWS
    assert cameras.Cameras(BODIES["s1u_observer"]).views == ("head", "torso")
    assert cameras.Cameras(["wrist_left", "head"]).views == ("head", "wrist_left")  # the wall's order, however listed
    assert cameras.TOPIC % cameras.VENDOR["torso"] == "/astribot_camera/torso_rgbd/color_compress/compressed"
    raw, jpeg = message()
    assert camera_frames.jpeg_of(raw) == jpeg  # the camera's own JPEG, taken out of the message without decoding


def test_a_camera_is_ok_slow_stale_or_absent_by_its_topic_alone(tmp_path):
    robot = Robot(tmp_path)
    robot.sending = {"head", "torso", "wrist_left"}
    robot.rate["torso"] = 6
    robot.run(10)
    said = robot.said()
    assert said["state"] == "recovering" and set(said) == {"state", "cameras", "updated_at"}
    assert {view: camera["state"] for view, camera in said["cameras"].items()} == {
        "head": "ok", "torso": "ok", "wrist_left": "ok", "wrist_right": "absent"}  # under 10 a second, not yet for 30 s
    assert said["cameras"]["head"] == dict(state="ok", fps=30.0, age_seconds=0.0, step=0, attempts=0, next_attempt_at=None,
                                           last_action=None, last_result=None, diagnosis=None, usb=None, usb_advice=None, reason=None)
    assert said["cameras"]["torso"]["fps"] == 6.0 and said["cameras"]["wrist_right"]["age_seconds"] is None
    robot.run(25)
    assert robot.said()["cameras"]["torso"]["state"] == "slow"
    robot.sending = {"head", "torso"}
    robot.run(5)
    assert robot.cameras.states(robot.now)["wrist_left"] == "ok"  # for the ladder 5 s without a frame is not yet stale
    robot.run(1)
    left = robot.said()["cameras"]["wrist_left"]
    assert left["state"] == "stale" and left["age_seconds"] == 6.0
    # Back again: stale no more at once, and not slow for the seconds its rate takes to show.
    robot.sending = {"head", "torso", "wrist_left"}
    robot.run(1)
    assert robot.said()["cameras"]["wrist_left"]["state"] == "ok"
    # A body's slow cameras alone are degraded, not recovering.
    observer = Robot(tmp_path, "s1u_observer")
    observer.rate["torso"] = 6
    observer.run(40)
    assert observer.said()["state"] == "degraded" and set(observer.said()["cameras"]) == {"head", "torso"}


def test_the_ladder_restarts_the_driver_resets_the_usb_and_says_stuck(tmp_path):
    robot = Robot(tmp_path)
    robot.sending = {"torso", "wrist_left", "wrist_right"}  # the head camera wedged (s1u_01 11-13)
    robot.run(89)
    assert not robot.restarts and not robot.events and robot.said()["cameras"]["head"]["step"] == 0  # the first 90 s
    robot.run(1)
    assert robot.restarts == [90.0]
    head = robot.said()["cameras"]["head"]
    assert head["step"] == 1 and head["attempts"] == 1 and head["last_action"] == "driver_restart" and head["last_result"] == "restarted"
    assert head["next_attempt_at"] == 1795000000 + 135 and robot.said()["cameras"]["torso"]["step"] == 0
    assert robot.events == [("CameraDriverRestart", "the camera driver restarted for head (no frames)", "Normal")]
    # 45 s between the two restarts; 90 s after the second the USB reset is asked for.
    robot.run(150)
    assert robot.restarts == [90.0, 135.0]
    request = json.loads((tmp_path / "reset-request").read_text())
    assert request["cameras"] == ["head_rgbd"] and len(request["id"]) == 32  # the vendor's name, as the Orin knows it
    head = robot.said()["cameras"]["head"]
    assert head["step"] == 2 and head["attempts"] == 2 and head["last_action"] == "usb_reset" and head["last_result"] == "asked"
    assert robot.said()["state"] == "recovering"
    # A result of another request is not this one's.
    (tmp_path / "reset-result").write_text(json.dumps(dict(id="0" * 32, ok=True, detail="reset ok old")))
    robot.run(10)
    assert len(robot.restarts) == 2
    (tmp_path / "reset-result").write_text(json.dumps(dict(id=request["id"], ok=True, reset=["head_rgbd"], missing=[], detail="reset ok head_rgbd bus 002 dev 008")))
    robot.run(1)
    assert len(robot.restarts) == 3  # the driver once more after the reset
    assert robot.events[-2:] == [
        ("CameraUsbReset", "USB reset of head: reset ok head_rgbd bus 002 dev 008", "Normal"),
        ("CameraDriverRestart", "the camera driver restarted for head (after the USB reset)", "Normal")]
    assert robot.said()["cameras"]["head"]["last_result"] == "reset ok head_rgbd bus 002 dev 008; driver restarted"
    robot.run(44)
    assert robot.said()["state"] == "recovering"
    robot.run(1)
    said = robot.said()
    assert said["state"] == "stuck" and said["cameras"]["head"]["step"] == 3 and said["cameras"]["head"]["next_attempt_at"] is None
    assert said["cameras"]["head"]["last_result"] == "相机需要断电或 USB 复位" == camera_reasons.STUCK.text
    # What the Orin shows of it is asked for; the Event says both once the orin container answers.
    asked = json.loads((tmp_path / "diagnose-request").read_text())
    assert asked["cameras"] == ["head_rgbd"] and robot.events[-1][0] == "CameraDriverRestart"
    (tmp_path / "diagnose-result").write_text(json.dumps(dict(id=asked["id"], cameras={"head_rgbd": "厂商相机进程在跑"})))
    robot.run(1)
    assert robot.events[-1] == ("CameraStuck", "head: 相机需要断电或 USB 复位；厂商相机进程在跑", "Warning")
    assert robot.said()["cameras"]["head"]["diagnosis"] == "厂商相机进程在跑"
    assert not (tmp_path / "diagnose-request").exists() and not (tmp_path / "reset-request").exists()  # each done once
    # Another camera that stalls at once has a ladder of its own: a driver restart 30 s after, not the head's stuck.
    robot.sending.discard("wrist_left")
    stopped = robot.now
    robot.run(36)
    assert robot.restarts[-1] == stopped + 36 and robot.said()["cameras"]["wrist_left"]["attempts"] == 1
    assert robot.events[-1] == ("CameraDriverRestart", "the camera driver restarted for wrist_left (no frames)", "Normal")
    robot.sending.add("wrist_left")
    # Its driver once an hour, from an hour after it was given up, whether or not a Run uses the robot (user 12-10);
    # it stays stuck meanwhile.
    while len(robot.restarts) == 4:
        robot.run(1)
    assert robot.restarts[-1] == robot.now and robot.events[-1] == (
        "CameraDriverRestart", "the camera driver restarted for head (stuck)", "Normal")
    assert robot.said()["state"] == "stuck" and robot.said()["cameras"]["head"]["last_result"] == camera_reasons.STUCK.text
    retried = robot.now
    # A moment of frames is not out of stuck, nor called ok: stalled again, stuck again at once, and nothing until the next hour.
    robot.sending.add("head")
    robot.run(2)
    assert robot.said()["state"] == "recovering" and robot.said()["cameras"]["head"]["step"] == 3
    robot.sending.discard("head")
    robot.run(6)
    assert robot.said()["state"] == "stuck"
    robot.run(retried + 3599 - robot.now)
    assert len(robot.restarts) == 5
    robot.run(1)
    assert robot.restarts[-1] == retried + 3600
    events = len(robot.events)
    # Five minutes of frames (someone powered it off and on, reseated it): out of stuck, and a stall is the ladder's
    # again, from its start since the others have sent all along.
    robot.sending.add("head")
    robot.run(300)
    assert len(robot.events) == events and robot.said()["state"] == "recovering"
    robot.run(1)
    head = robot.said()["cameras"]["head"]
    assert robot.events[-1] == ("CameraBack", "head is no longer stuck: it has sent for 300 s", "Normal")
    assert robot.said()["state"] == "ok"
    assert head["step"] == 0 and head["diagnosis"] is None and head["last_action"] == "stuck"
    robot.sending.discard("head")
    stopped = robot.now
    robot.run(35)
    assert len(robot.restarts) == 6
    robot.run(1)
    assert robot.restarts[-1] == stopped + 36 and robot.said()["cameras"]["head"]["attempts"] == 1
    # The frames are back for a moment: said ok, and where it is on the ladder stays said (s1u-03 11-21: back 5 to
    # 70 s at a time, and a 0th step said while it went on up the ladder).
    restarted = robot.restarts[-1]
    robot.sending.add("head")
    robot.run(2)
    head = robot.said()["cameras"]["head"]
    assert robot.said()["state"] == "ok" and head["step"] == 1 and head["attempts"] == 1
    assert head["last_action"] == "driver_restart"
    # Stalled again (the Femto Bolt of 11-13 sent a burst now and then): the ladder goes on where it was, 45 s after
    # the restart, not from its start.
    robot.sending.discard("head")
    robot.run(restarted + 44 - robot.now)
    assert robot.restarts[-1] == restarted
    robot.run(1)
    assert robot.restarts[-1] == restarted + 45 and robot.said()["cameras"]["head"]["attempts"] == 2


def test_a_camera_that_stalls_again_soon_after_its_usb_reset_is_stuck_at_once_and_the_others_keep_the_ladder(tmp_path):
    """s1u-03 11-21: the head's colour stream stopped 25 s to 3 min after each USB reset, and every hour the ladder
    restarted the driver of every camera again."""
    robot = Robot(tmp_path)
    (tmp_path / "usb").write_text(json.dumps({"head_rgbd": dict(path="2-3.3.3", device=11, speed=5000, hubs=["0bda:0420", "0424:5806"])}))
    robot.sending = {"torso", "wrist_left", "wrist_right"}
    robot.run(225)
    request = json.loads((tmp_path / "reset-request").read_text())
    (tmp_path / "reset-result").write_text(json.dumps(dict(id=request["id"], ok=True, reset=["head_rgbd"], missing=[], detail="reset ok head_rgbd bus 002 dev 012")))
    robot.run(1)
    assert len(robot.restarts) == 3
    robot.sending.add("head")  # back 1 s after the reset, for 100 s
    robot.run(100)
    robot.sending.discard("head")
    robot.run(35)
    assert robot.said()["state"] == "recovering"
    robot.run(1)
    head = robot.said()["cameras"]["head"]
    assert robot.said()["state"] == "stuck" and head["step"] == 3 and len(robot.restarts) == 3
    assert head["last_result"] == "疑似硬件：USB 复位后 100 秒又停，需要断电或现场检查接线" + camera_reasons.HEAD_CHECKS
    assert json.loads((tmp_path / "diagnose-request").read_text())["cameras"] == ["head_rgbd"]
    # Another camera that stalls has the whole ladder; the stuck one is no step of it.
    robot.sending.discard("wrist_left")
    stopped = robot.now
    robot.run(36)
    assert robot.restarts[-1] == stopped + 36 and robot.events[-1] == (
        "CameraDriverRestart", "the camera driver restarted for wrist_left (no frames)", "Normal")
    assert robot.said()["cameras"]["head"]["step"] == 3 and robot.said()["cameras"]["wrist_left"]["step"] == 1
    robot.sending.add("wrist_left")
    robot.run(1)
    assert robot.said()["state"] == "stuck"
    # A new device number on the same port (re-enumerated: every USB reset does it) is not out of stuck.
    (tmp_path / "usb").write_text(json.dumps({"head_rgbd": dict(path="2-3.3.3", device=12, speed=5000, hubs=["0bda:0420", "0424:5806"])}))
    robot.run(1)
    assert robot.said()["state"] == "stuck" and len(robot.restarts) == 4
    # The orin container silent: the Event says so after 300 s.
    robot.run(300 - 38)
    assert robot.events[-1] == ("CameraStuck", "head: " + head["last_result"] + "；orin 容器没有回答", "Warning")
    assert not (tmp_path / "diagnose-request").exists()  # nobody waits for it any more: not done late
    # Moved to another port: out of stuck, and its ladder from the start at once.
    (tmp_path / "usb").write_text(json.dumps({"head_rgbd": dict(path="2-2", device=3, speed=5000, hubs=[])}))
    robot.run(1)
    head = robot.said()["cameras"]["head"]
    assert robot.events[-2] == ("CameraBack", "head is no longer stuck: it moved to USB 2-2 (was 2-3.3.3)", "Normal")
    assert robot.events[-1] == ("CameraDriverRestart", "the camera driver restarted for head (no frames)", "Normal")
    assert robot.said()["state"] == "recovering" and head["step"] == 1 and head["attempts"] == 1 and len(robot.restarts) == 5


def test_a_driver_restart_for_another_camera_does_not_make_a_reset_camera_suspect(tmp_path):
    """Its blank of about 25 s is no stall of the camera's own; nor are frames while the driver restarts after the
    reset."""
    robot = Robot(tmp_path)
    robot.sending = {"torso", "wrist_left", "wrist_right"}
    robot.run(225)
    request = json.loads((tmp_path / "reset-request").read_text())
    (tmp_path / "reset-result").write_text(json.dumps(dict(id=request["id"], ok=True, reset=["head_rgbd"], missing=[], detail="reset ok head_rgbd bus 002 dev 012")))
    robot.run(1)
    robot.sending.add("head")
    robot.run(100)
    # The wrist stalls; its restarts blank every camera for 25 s.
    robot.sending.discard("wrist_left")
    robot.run(36)
    assert len(robot.restarts) == 4
    robot.sending.discard("head")
    robot.run(25)
    robot.sending.add("head")
    robot.run(30)
    assert "head" not in robot.recovery.ladder.stuck and robot.said()["cameras"]["head"]["state"] == "ok"


def usb(path):
    return dict(path=path, device=7, speed=5000, hubs=["0bda:0420", "0424:5806"][:path.count(".")])


def wired(directory, head, torso, left, right):
    (directory / "usb").write_text(json.dumps({"head_rgbd": usb(head), "torso_rgbd": usb(torso), "left_wrist_rgbd": usb(left),
                                               "right_wrist_rgbd": usb(right), "head_stereo": usb("1-4.3.6")}))


def test_each_cameras_usb_position_is_reported_and_a_wrist_on_the_heads_root_port_is_advised_to_move(tmp_path):
    robot = Robot(tmp_path)
    robot.run(1)
    assert all(camera["usb"] is None and camera["usb_advice"] is None for camera in robot.said()["cameras"].values())
    wired(tmp_path, "2-1.3.3", "2-1.4", "2-1.2", "2-3.2")
    robot.run(1)
    said = robot.said()["cameras"]
    assert said["head"]["usb"] == usb("2-1.3.3")
    assert said["wrist_left"]["usb_advice"].startswith("头部相机与 wrist_left 接在同一个 USB 根口（头部 2-1.3.3，wrist_left 2-1.2）")
    assert all(said[view]["usb_advice"] is None for view in ("head", "torso", "wrist_right"))
    wired(tmp_path, "2-2", "2-3.2.6", "2-3.2.4", "2-3.2.3")  # the head on a root port of its own
    robot.run(1)
    assert all(camera["usb_advice"] is None for camera in robot.said()["cameras"].values())


def test_a_head_whose_stream_stops_and_comes_back_is_said_so_and_degraded_when_it_does_often(tmp_path):
    robot = Robot(tmp_path)

    def stopped(stops):
        (tmp_path / "usb").write_text(json.dumps({"head_rgbd": dict(usb("2-1.3.3"), stops=stops)}))
        robot.run(1)
        return robot.said()["state"], robot.said()["cameras"]["head"]["usb_advice"]

    robot.run(400)
    assert stopped(0) == ("ok", None)
    state, advice = stopped(1)
    assert state == "ok" and "停了 1 次" in advice and advice.endswith(camera_reasons.HEAD_CHECKS)
    assert stopped(camera_recovery.LINK_STOPS)[0] == "degraded"
    robot.run(400)
    assert not robot.restarts and not robot.events and not robot.recovery.ladder.stuck  # it sends: no step of the ladder
    assert stopped(0) == ("ok", None)


def test_a_wrist_that_loses_its_frames_to_the_head_on_its_root_port_is_stuck_until_the_plugs_are_moved(tmp_path):
    """Its outages are too short for the ladder: it flapped between ok and recovering, and nobody was called."""
    robot = Robot(tmp_path)
    wired(tmp_path, "2-1.3.3", "2-1.4", "2-1.2", "2-3.2")
    robot.run(400)
    assert robot.said()["state"] == "ok"  # the wiring alone is no fault: a head without depth leaves the wrist its frames

    def flap(seconds):  # 10 s good, 20 s bad
        for _ in range(0, seconds, 30):
            robot.sending.add("wrist_left")
            robot.run(10)
            robot.sending.discard("wrist_left")
            robot.run(20)

    flap(300)
    said = robot.said()
    assert said["state"] == "stuck" and said["cameras"]["wrist_left"]["step"] == 3
    assert said["cameras"]["wrist_left"]["last_result"] == said["cameras"]["wrist_left"]["usb_advice"]
    assert json.loads((tmp_path / "diagnose-request").read_text())["cameras"] == ["left_wrist_rgbd"]
    robot.sending.add("wrist_left")
    robot.run(5)
    assert robot.said()["state"] == "stuck"  # its good seconds are no repair
    flap(2 * int(camera_recovery.STUCK_RETRY_SECONDS))
    assert not robot.restarts and robot.said()["state"] == "stuck"  # nor are restarts, which blank the others
    wired(tmp_path, "2-3.2.3", "2-1.4", "2-1.2", "2-1.3")
    robot.sending.add("wrist_left")
    robot.run(1)
    assert robot.events[-1] == ("CameraBack", "wrist_left is no longer stuck: it no longer shares the head's USB root port", "Normal")
    assert robot.said()["state"] == "ok"


def test_a_camera_connected_but_silent_on_the_usb_is_said_so_and_not_called_missing(tmp_path):
    robot = Robot(tmp_path)
    robot.sending.discard("head")
    robot.run(225)

    def answer(**result):
        request = json.loads((tmp_path / "reset-request").read_text())
        (tmp_path / "reset-result").write_text(json.dumps(dict(
            id=request["id"], ok=False, reset=[], missing=["head_rgbd"], failed={}, detail="no USB device of head_rgbd", **result)))
        robot.run(1)
        return robot.said()["cameras"]["head"]["last_result"]

    assert answer(unanswering=["2-3.2.3"]) == camera_reasons.UNANSWERING.text % "2-3.2.3" and robot.said()["state"] == "stuck"
    robot.run(camera_recovery.STUCK_RETRY_SECONDS)
    assert answer(unanswering=[]) == camera_reasons.NO_DEVICE.text  # its port's power anew each hour, as for one not there
    assert not (tmp_path / "reset-request").exists() and len(robot.restarts) == 2


def test_a_stuck_camera_off_the_bus_stays_stuck_for_its_reason_when_its_retry_reset_is_not_answered(tmp_path):
    """Its record is what the repair pipeline and the next retry go by: a lost reason had the whole driver restarted."""
    robot = Robot(tmp_path)
    robot.sending.discard("head")
    robot.run(225)
    request = json.loads((tmp_path / "reset-request").read_text())
    (tmp_path / "reset-result").write_text(json.dumps(dict(id=request["id"], ok=False, reset=[], missing=["head_rgbd"], failed={},
                                                           detail="no USB device of head_rgbd")))
    robot.run(1)
    stuck = robot.said()["cameras"]["head"]
    assert stuck["step"] == 3 and stuck["last_result"] == camera_reasons.NO_DEVICE.text
    robot.run(camera_recovery.STUCK_RETRY_SECONDS)
    asked = json.loads((tmp_path / "reset-request").read_text())["id"]
    robot.run(camera_orin.ANSWER_SECONDS)
    head = robot.said()["cameras"]["head"]
    assert robot.events[-1] == ("CameraUsbReset", "USB reset of head: the orin container did not answer", "Warning")
    assert (head["step"], head["last_result"], head["next_attempt_at"]) == (3, camera_reasons.NO_DEVICE.text, None)
    robot.run(camera_recovery.STUCK_RETRY_SECONDS - camera_orin.ANSWER_SECONDS)
    assert json.loads((tmp_path / "reset-request").read_text())["id"] != asked and len(robot.restarts) == 2  # its port again
    # Back on the bus, the Orin powered anew: its ladder from the start.
    (tmp_path / "usb").write_text(json.dumps({"head_rgbd": dict(path="2-3.3.3", device=13)}))
    robot.run(1)
    assert robot.events[-1] == ("CameraBack", "head is no longer stuck: it is on USB 2-3.3.3 again", "Normal")


def test_the_vendors_service_away_is_no_attempt_and_the_orins_silence_ends_the_wait(tmp_path):
    robot = Robot(tmp_path, "s1u_observer")
    robot.sending = set()  # after a boot: the driver does not run yet
    robot.fails = "service [/astribot_system_monitor/camera_control_command] unavailable"
    robot.run(1000)
    head = robot.said()["cameras"]["head"]
    # Asked every 45 s from 90 s, no backoff and no USB reset; after 5 minutes of it the cameras are stuck, which
    # the robot's repair takes up, and the driver is asked on.
    assert head["state"] == "absent" and head["step"] == 3 and head["attempts"] == 0 and robot.said()["state"] == "stuck"
    assert head["last_result"] == camera_reasons.NO_SERVICE.text % ("vendor service failed: " + robot.fails)
    assert not (tmp_path / "reset-request").exists()
    assert len([event for event in robot.events if event[0] == "CameraDriverRestart"]) == 21
    # The monitor is up: the driver starts on the restart's True within 45 s, and the cameras send.
    robot.fails = None
    robot.run(60)
    assert len(robot.restarts) == 1
    robot.sending = {"head", "torso"}
    robot.run(301)
    assert robot.said()["state"] == "ok" and not robot.recovery.ladder.places
    # An orin container that does not answer: after 300 s the reset is asked again after the pause, no driver
    # restart for a reset that did not run, and never stuck for it.
    robot.sending = {"head"}
    robot.run(6 + 30 + 45 + 90)
    torso = robot.said()["cameras"]["torso"]
    assert torso["step"] == 2 and len(robot.restarts) == 3
    asked = json.loads((tmp_path / "reset-request").read_text())["id"]
    robot.run(300)
    torso = robot.said()["cameras"]["torso"]
    assert torso["last_result"] == "the orin container did not answer" and torso["next_attempt_at"] == round(robot.recovery.ladder.wall()) + 180
    assert robot.events[-1] == ("CameraUsbReset", "USB reset of torso: the orin container did not answer", "Warning")
    assert len(robot.restarts) == 3 and not (tmp_path / "reset-request").exists()
    robot.run(179)
    assert not (tmp_path / "reset-request").exists()
    robot.run(1)
    assert json.loads((tmp_path / "reset-request").read_text())["id"] != asked and robot.said()["state"] == "recovering"
    # It did not run on the Orin (ssh away): asked again after 360 s, and the head that works is not blanked.
    request = json.loads((tmp_path / "reset-request").read_text())
    (tmp_path / "reset-result").write_text(json.dumps(dict(id=request["id"], ok=False, detail="ssh: connect timed out")))
    robot.run(1)
    torso = robot.said()["cameras"]["torso"]
    assert torso["last_result"] == "ssh: connect timed out" and torso["step"] == 2 and len(robot.restarts) == 3
    assert torso["next_attempt_at"] == round(robot.recovery.ladder.wall()) + 360 and robot.said()["state"] == "recovering"
    # Not on the Orin's USB at all: stuck at once, saying the reset was not done.
    robot.run(360)
    request = json.loads((tmp_path / "reset-request").read_text())
    (tmp_path / "reset-result").write_text(json.dumps(dict(id=request["id"], ok=False, reset=[], missing=["torso_rgbd"],
                                                           detail="no USB device of torso_rgbd")))
    robot.run(1)
    torso = robot.said()["cameras"]["torso"]
    assert robot.said()["state"] == "stuck" and torso["last_result"] == camera_reasons.NO_DEVICE.text and len(robot.restarts) == 3
    assert json.loads((tmp_path / "diagnose-request").read_text())["cameras"] == ["torso_rgbd"]


def test_a_usb_reset_the_kernel_refused_is_stuck_at_once(tmp_path):
    """Not asked again for hours while the camera stays dark (s1u-014 12-03)."""
    robot = Robot(tmp_path)
    robot.sending = {"head", "wrist_left", "wrist_right"}
    robot.run(240)
    request = json.loads((tmp_path / "reset-request").read_text())
    assert request["cameras"] == ["torso_rgbd"]
    (tmp_path / "reset-result").write_text(json.dumps(dict(id=request["id"], ok=False, reset=[], missing=[],
                                                           failed={"torso_rgbd": "No such device"}, detail="torso_rgbd: No such device")))
    robot.run(1)
    torso = robot.said()["cameras"]["torso"]
    assert robot.said()["state"] == "stuck" and torso["last_result"] == camera_reasons.RESET_FAILED.text % "No such device"


def test_the_driver_restart_after_a_usb_reset_counts_for_every_camera_down_with_restarts_to_go(tmp_path):
    """Not one for the reset camera and another for a camera that stalled meanwhile a second later, in the middle of
    the first's driver start."""
    robot = Robot(tmp_path)
    robot.sending = {"torso", "wrist_left", "wrist_right"}
    robot.run(190)
    robot.sending.discard("torso")
    robot.run(35)
    request = json.loads((tmp_path / "reset-request").read_text())
    assert request["cameras"] == ["head_rgbd"] and len(robot.restarts) == 2
    robot.run(5)  # the torso down for 39 s while the orin container works
    (tmp_path / "reset-result").write_text(json.dumps(dict(id=request["id"], ok=True, reset=["head_rgbd"], missing=[],
                                                           detail="reset ok head_rgbd bus 002 dev 012")))
    robot.run(1)
    assert robot.restarts[-1] == robot.now and len(robot.restarts) == 3
    assert robot.events[-1] == ("CameraDriverRestart", "the camera driver restarted for head, torso (after the USB reset of head)", "Normal")
    torso = robot.said()["cameras"]["torso"]
    assert torso["step"] == 1 and torso["attempts"] == 1 and torso["next_attempt_at"] == round(robot.recovery.ladder.wall()) + 45
    robot.run(44)
    assert len(robot.restarts) == 3


def test_a_slow_camera_gets_the_driver_restart_only_and_once_an_hour(tmp_path):
    robot = Robot(tmp_path)
    robot.rate["wrist_right"] = 5
    robot.run(89)
    assert not robot.restarts
    robot.run(1)
    assert robot.restarts == [90.0] and robot.said()["state"] == "degraded"
    right = robot.said()["cameras"]["wrist_right"]
    assert right["state"] == "slow" and right["step"] == 1 and right["last_action"] == "driver_restart"
    assert right["next_attempt_at"] == 1795000000 + 90 + 3600
    assert robot.events == [("CameraDriverRestart", "the camera driver restarted for wrist_right (under 10 frames a second)", "Normal")]
    # The restart blanks every camera for about 25 s: no camera failure, nothing more done.
    robot.sending = set()
    robot.run(25)
    assert robot.said()["state"] == "recovering"
    robot.sending = set(robot.cameras.views)
    robot.run(3574)
    assert len(robot.restarts) == 1 and not (tmp_path / "reset-request").exists()
    robot.run(1)
    assert len(robot.restarts) == 2


def test_a_reset_the_frames_came_back_before_is_withdrawn(tmp_path):
    (tmp_path / "reset-request").write_text(json.dumps(dict(id="0" * 32, cameras=["head_rgbd"])))
    robot = Robot(tmp_path, "s1u_observer")
    assert not (tmp_path / "reset-request").exists()  # an earlier run's, which nobody waits for
    robot.sending = {"torso"}
    robot.run(510)
    asked = json.loads((tmp_path / "reset-request").read_text())["id"]
    robot.sending.add("head")
    robot.run(1)
    assert not (tmp_path / "reset-request").exists() and "CameraUsbReset" not in [event[0] for event in robot.events]
    # Stalled again: asked again, 30 s after the frames stopped.
    robot.sending.discard("head")
    robot.run(35)
    assert not (tmp_path / "reset-request").exists()
    robot.run(1)
    assert json.loads((tmp_path / "reset-request").read_text())["id"] != asked


def test_a_restarted_ros_master_ends_the_process():
    """rospy does not subscribe again at a new master: the process ends (vital) and kubelet starts it afresh."""
    pids = [101, 101, 202]
    master = SimpleXMLRPCServer(("127.0.0.1", 0), logRequests=False)
    master.register_function(lambda caller: [1, "", pids.pop(0) if len(pids) > 1 else pids[0]], "getPid")
    threading.Thread(target=master.serve_forever, daemon=True).start()
    assert cameras.watch_master("http://127.0.0.1:%d" % master.server_address[1], "/s1u_cameras") is None and len(pids) == 1
    master.shutdown()
    master.server_close()


def test_the_node_is_written_when_the_state_changes_and_not_for_rates_and_ages(tmp_path):
    robot = Robot(tmp_path, "s1u_observer")
    patches = []
    robot.run(3)
    published = cameras.publish(robot.said(), None, patches.append)
    assert patches[0]["labels"] == {"rlark.io/camera-state": "ok"}
    annotation = json.loads(patches[0]["annotations"]["rlark.io/cameras"])
    assert annotation == robot.said() and set(annotation["cameras"]) == {"head", "torso"}
    robot.rate["head"] = 29
    robot.run(3)
    assert cameras.publish(robot.said(), published, patches.append) == published and len(patches) == 1
    robot.sending = {"torso"}
    robot.run(6)
    published = cameras.publish(robot.said(), published, patches.append)
    assert patches[1]["labels"] == {"rlark.io/camera-state": "recovering"}
    assert json.loads(patches[1]["annotations"]["rlark.io/cameras"])["cameras"]["head"]["state"] == "stale"

    def away(patch):
        raise OSError("the API server is away")

    robot.sending = {"head", "torso"}
    robot.run(2)
    assert cameras.publish(robot.said(), published, away) == published  # written at the next look
    assert cameras.publish(robot.said(), published, patches.append) != published and patches[2]["labels"] == {"rlark.io/camera-state": "ok"}


@contextmanager
def camera_http(tmp_path, **options):
    cameras_ = cameras.Cameras(BODIES["s1u_observer"], wall=lambda: 1795000000.05)
    recovery = cameras.Recovery(cameras_, lambda: None, tmp_path, lambda *event: None)
    with ThreadingHTTPServer(("127.0.0.1", 0), cameras.handler(cameras_, recovery, **options)) as server:
        server.daemon_threads = True
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield cameras_, server.server_address[1]
        finally:
            server.shutdown()
            thread.join()


@pytest.fixture
def served(tmp_path):
    with camera_http(tmp_path) as (cameras_, port):
        def get(path):
            connection = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
            connection.request("GET", path)
            return connection.getresponse()

        yield cameras_, get


def test_unconfigured_camera_source_leaves_jpeg_available(tmp_path):
    with camera_http(tmp_path) as (cameras_, port):
        raw, jpeg = message()
        cameras_.receive("head", raw)
        with closing(http.client.HTTPConnection("127.0.0.1", port, timeout=5)) as connection:
            connection.request("PUT", "/cameras/head/h264-lease", headers={"X-RLark-Camera-Source-Key": "k" * 32})
            with connection.getresponse() as response:
                assert response.status == 404
            connection.request("GET", "/cameras/head.jpg")
            with connection.getresponse() as response:
                assert response.status == 200
                assert response.getheader("Content-Type") == "image/jpeg"
                assert response.read() == jpeg
            connection.request("GET", "/cameras/head/stream")
            with connection.getresponse() as response:
                assert response.status == 200
                assert part(response)[1] == jpeg


def test_camera_source_lease_authentication_concurrency_and_expiry(tmp_path, monkeypatch):
    key = "k" * 32
    clock = SimpleNamespace(now=0)
    monkeypatch.setattr(camera_rtsp, "time", SimpleNamespace(monotonic=lambda: clock.now))
    workers = queue.Queue()
    stopped = threading.Event()

    def publish(frame, destination, fps, active):
        workers.put((threading.current_thread(), frame(), destination, fps, active))
        while active():
            threading.Event().wait(0.01)
        stopped.set()
        return "lease_expired"

    monkeypatch.setattr(camera_rtsp, "publish", publish)
    cameras_ = cameras.Cameras(BODIES["s1u_observer"], clock=lambda: clock.now)
    raw, jpeg = message()
    cameras_.receive("head", raw)
    source = camera_rtsp.SourceLease(cameras_.jpeg, "rtsps://media.internal/robot/s1u-01/", "s1u-01", "publisher", "password")
    with camera_http(tmp_path, source_lease=source, source_key=key) as (_, port):
        first, second = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"

        def change(method, view="head", reader=first, supplied=key, body=None, headers=None, path=None):
            headers = dict(headers or {})
            if supplied is not None:
                headers["X-RLark-Camera-Source-Key"] = supplied
            if path is not None:
                headers["X-RLark-Camera-Source-Path"] = path
            else:
                headers["X-RLark-Camera-Source-Path"] = source.path + "/" + view
            with closing(http.client.HTTPConnection("127.0.0.1", port, timeout=5)) as connection:
                connection.request(method, "/cameras/%s/h264-lease/%s" % (view, reader), body=body, headers=headers)
                with connection.getresponse() as response:
                    assert key.encode() not in response.read()
                    return response.status

        assert change("PUT", supplied=None) == 403
        assert change("PUT", supplied="wrong") == 403
        assert change("PUT", body=b"x") == 400
        assert change("PUT", headers={"Transfer-Encoding": "chunked"}) == 400
        assert change("PUT", view="wrist_left") == 404
        assert change("PUT", view="wall") == 404
        assert change("PUT", path="/robot/other-node/head") == 409
        assert workers.empty()
        try:
            with ThreadPoolExecutor(max_workers=4) as pool:
                assert list(pool.map(lambda _: change("PUT"), range(4))) == [204] * 4
            assert change("PUT", reader=second) == 204
            worker, frame, destination, fps, active = workers.get(timeout=2)
            assert frame == (jpeg, 0, 1)
            assert destination == "rtsps://publisher:password@media.internal/robot/s1u-01/head"
            assert fps == 8 and active()
            assert change("PUT", view="torso") == 409
            assert change("DELETE", reader=first) == 204
            assert active()
            assert not stopped.is_set()
            assert change("DELETE", reader=second) == 204
            assert stopped.wait(timeout=2)
            assert not active()
            clock.now = 19
            assert change("PUT", reader=first) == 204
            clock.now = 20
            assert active()
            clock.now = 39
            assert not active()
        finally:
            change("DELETE", reader=first)
        worker.join(timeout=2)
        assert not worker.is_alive()


def test_rtsp_source_credentials_are_separate_from_the_url_prefix():
    source = camera_rtsp.SourceLease(
        lambda view: (b"frame", 0, 1),
        "rtsp://media.internal/robot-agent/s1u-01/",
        "s1u-01",
        username="pilot-publisher",
        password="p@ss word",
    )
    assert source.destination_prefix == "rtsp://pilot-publisher:p%40ss%20word@media.internal/robot-agent/s1u-01"
    assert source.path == "/robot-agent/s1u-01"
    with pytest.raises(ValueError, match="outside the URL"):
        camera_rtsp.SourceLease(lambda view: None, "rtsp://publisher:password@media.internal/robot/s1u-01", "s1u-01", username="publisher", password="password")


def test_addon_ffmpeg_encodes_camera_jpeg_as_h264(tmp_path):
    _, jpeg = message()
    destination = "rtsp://media.internal/robot/s1u-01/head"
    command = camera_rtsp.encoder_command(destination, 8)
    assert command[-5:] == ["-f", "rtsp", "-rtsp_transport", "tcp", destination]
    # Exercise the packaged encoder and camera filters with a local output.
    output = tmp_path / "preview.h264"
    subprocess.run(command[:-5] + ["-f", "h264", str(output)], input=jpeg, check=True, timeout=10)
    probe = subprocess.run(["ffprobe", "-v", "error", "-show_streams", "-of", "json", str(output)],
                           stdout=subprocess.PIPE, check=True, timeout=5)
    stream, = json.loads(probe.stdout)["streams"]
    assert stream["codec_name"] == "h264"
    assert stream["profile"] == "Constrained Baseline"
    assert (stream["width"], stream["height"]) == (854, 480)
    # FFprobe can label full-range 4:2:0 from the JPEG input as yuvj420p.
    assert stream["pix_fmt"] in {"yuv420p", "yuvj420p"}


def image(jpeg):
    return cv2.imdecode(numpy.frombuffer(jpeg, numpy.uint8), cv2.IMREAD_COLOR)


def part(response):
    """One part of a multipart stream: (its headers, its JPEG)."""
    assert response.fp.readline() == b"--s1ucamera\r\n"
    headers = {}
    for line in iter(response.fp.readline, b"\r\n"):
        name, value = line.decode().strip().split(": ")
        headers[name] = value
    jpeg = response.fp.read(int(headers["Content-Length"]))
    assert response.fp.readline() == b"\r\n"
    return headers, jpeg


def test_body_route_becomes_available_without_changing_camera_report(tmp_path):
    observed = None
    cameras_ = cameras.Cameras(BODIES["s1u_observer"], wall=lambda: 1795000000.05)
    recovery = cameras.Recovery(cameras_, lambda: None, tmp_path, lambda *event: None)
    with ThreadingHTTPServer(("127.0.0.1", 0), cameras.handler(cameras_, recovery, body_state=lambda: observed)) as server:
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            with closing(http.client.HTTPConnection("127.0.0.1", server.server_address[1], timeout=5)) as connection:
                connection.request("GET", "/body-state")
                response = connection.getresponse()
                assert response.status == 404
                response.read()
            observed = {"body": "s1u_observer", "nodeUID": "node-instance", "version": 1, "joints": [], "endpoints": []}
            with closing(http.client.HTTPConnection("127.0.0.1", server.server_address[1], timeout=5)) as connection:
                connection.request("GET", "/body-state")
                response = connection.getresponse()
                assert response.status == 200 and json.loads(response.read()) == observed
            with closing(http.client.HTTPConnection("127.0.0.1", server.server_address[1], timeout=5)) as connection:
                connection.request("GET", "/cameras")
                response = connection.getresponse()
                assert response.status == 200 and set(json.loads(response.read())["cameras"]) == {"head", "torso"}
        finally:
            server.shutdown()


def test_the_port_serves_the_state_each_views_jpeg_its_stream_and_the_wall(served):
    cameras_, get = served
    said = json.loads(get("/cameras").read())
    assert 0 < said["clock"]["received_ms"] <= said["clock"]["sent_ms"]
    assert said["state"] == "recovering" and said["cameras"]["torso"]["state"] == "absent"
    assert get("/cameras/head.jpg").status == 503 and get("/cameras/head/stream").status == 503  # no frame yet
    assert get("/cameras/wrist_left.jpg").status == 404 and get("/cameras/wrist_left/stream").status == 404  # not this body's
    assert get("/cameras/stereo.jpg").status == 404 and get("/status").status == 404 and get("/cameras/head").status == 404
    raw, jpeg = message((200, 30, 30), (1280, 720))
    cameras_.receive("head", raw)
    response = get("/cameras/head.jpg")
    assert response.status == 200 and response.getheader("Content-Type") == "image/jpeg" and response.read() == jpeg
    assert float(response.getheader("X-Age-Seconds")) < 2 and response.getheader("Cache-Control") == "no-store"
    for rate in ("0", "31", "x"):
        assert get("/cameras/head/stream?fps=" + rate).status == 400
    assert get("/cameras/wall/stream?fps=11").status == 400
    # A view's stream is the camera's own JPEGs, each with its age; a camera that stopped sends its last one again.
    response = get("/cameras/head/stream?fps=30")
    assert response.getheader("Content-Type") == "multipart/x-mixed-replace; boundary=s1ucamera"
    assert response.getheader("X-Accel-Buffering") == "no"
    headers, first = part(response)
    assert float(headers["X-Camera-Capture-Ms"]) == pytest.approx(1795000000000, abs=0.001)
    assert first == jpeg and headers["Content-Type"] == "image/jpeg" and float(headers["X-Age-Seconds"]) < 2
    other, second_jpeg = message((30, 200, 30))
    cameras_.receive("head", other)
    assert part(response)[1] == second_jpeg
    assert part(response)[1] == second_jpeg  # after a second without a new frame
    response.close()
    # A viewer over the robot's uplink asks for fewer pixels, or for a bitrate cap.
    for query in ("scale=3", "scale=2&kbps=x"):
        assert get("/cameras/head/stream?" + query).status == 400
    cameras_.receive("head", raw)
    response = get("/cameras/head/stream?scale=2")
    assert image(part(response)[1]).shape == (360, 640, 3)
    response.close()
    response = get("/cameras/head/stream?fps=30&kbps=%d" % (8 * len(jpeg) * 3 // 1000 + 1))  # a frame each ~1/3 s
    part(response)
    began = time.monotonic()
    cameras_.receive("head", raw)
    part(response)
    assert time.monotonic() - began > 0.2
    response.close()
    cameras_.receive("head", other)
    # The wall: 256 x 144, head and torso above the wrists, a view without a fresh frame black.
    wall = image(get("/cameras/wall.jpg").read())
    assert wall.shape == (144, 256, 3)
    blue, green, red = wall[36, 64]
    assert green > 150 and red < 90 and blue < 90  # the head's newest frame
    for x, y in ((192, 36), (64, 108), (192, 108)):
        assert wall[y, x].max() < 20  # torso without a frame, and the wrists this body lacks
    cameras_.receive("torso", wrap(b"not a JPEG"))
    cameras_.composed = (None, None)  # made anew, not the one of a moment ago
    assert image(cameras_.wall()).shape == (144, 256, 3)  # a frame that does not decode is a black cell
    response = get("/cameras/wall/stream")
    headers, jpeg = part(response)
    assert image(jpeg).shape == (144, 256, 3) and "X-Age-Seconds" not in headers
    response.close()


def test_a_camera_driver_that_is_gone_is_started_at_once_and_once_for_each_time(tmp_path, monkeypatch):
    robot, started, told = Robot(tmp_path), [], []
    # Each look's (seconds, cameras sending); at 2.2 s the vendor's monitor is away, asked again, and it takes.
    looks = iter([(0.1, camera_orin.VIEWS), (0.6, ()), (0.1, ()), (5.0, ()), (0.1, ("head",)), (0.6, ()), (0.1, ())])
    failing = iter([True, False, False])

    def start():
        started.append(round(robot.now, 1))
        if next(failing):
            raise RuntimeError("away")

    def look(seconds):
        if seconds != cameras.LOOK_SECONDS:
            return
        passed, sending = next(looks, (None, None))
        if passed is None:
            sys.exit()
        robot.now += passed
        for view in sending:
            robot.cameras.receive(view, bytes(12))

    monkeypatch.setattr(cameras.time, "sleep", look)
    for view in camera_orin.VIEWS:
        robot.cameras.receive(view, bytes(12))
    with pytest.raises(SystemExit):
        cameras.revive(robot.cameras, start, lambda *event: told.append(event[0]), lambda: -float("inf"))
    assert started == [0.7, 0.8, 6.5] and told == ["CameraDriverStart"] * 2


def test_cameras_that_go_silent_together_lost_their_driver_and_none_is_reset(tmp_path):
    """s1u-135 12-03: its head off the bus and given up, the repair's steps stopped the robot's driver and its motors,
    and the three cameras that worked went with them, twice: no stall of theirs."""
    robot = Robot(tmp_path)
    robot.sending = {"torso", "wrist_left", "wrist_right"}
    robot.recovery.ladder.note("head", reason="stuck")
    robot.recovery.retried_at = 0.0  # given up an hour after this test's 400 s
    robot.run(200)
    robot.sending, robot.fails = set(), None
    robot.run(200)  # the driver restarted every 45 s, which counts for no camera
    said = robot.said()["cameras"]
    assert len(robot.restarts) == 4 and not (tmp_path / "reset-request").exists()
    assert all(said[view]["attempts"] == 0 and said[view]["step"] == 1 for view in ("torso", "wrist_left", "wrist_right"))
    robot.sending = {"torso", "wrist_left", "wrist_right"}
    robot.run(10)
    assert robot.recovery.driver.vain_since is None
    # One that stalls by itself goes up its ladder as before.
    robot.sending = {"torso", "wrist_left"}
    robot.run(200)
    assert json.loads((tmp_path / "reset-request").read_text())["cameras"] == ["right_wrist_rgbd"]
    # Silent together for 5 minutes, the driver restarted in vain: stuck, the robot's repair.
    (tmp_path / "reset-request").unlink()
    again = Robot(tmp_path)
    again.sending = set()
    again.run(90 + 300 + 50)
    assert again.said()["state"] == "stuck" and again.said()["cameras"]["torso"]["last_result"] == camera_reasons.ALL_SILENT.text


def test_the_stuck_cameras_hourly_restart_and_the_silent_together_restart_do_not_feed_each_other(tmp_path):
    """s1u-147: the hourly restart for its stuck head blanked the three cameras that work for longer than the settle
    time, their restart for silence shortened the hourly one to 45 s, and the two restarted the driver 6 times in
    2 minutes."""
    robot = Robot(tmp_path)
    robot.recovery.ladder.note("head", reason="stuck")
    robot.recovery.ladder.note("head", last_result=camera_reasons.STUCK.text)
    robot.sending.discard("head")
    robot.recovery.retried_at = 0.0
    robot.run(200)
    blank_until = [0.0]

    def restart():  # each restart blanks every camera for 40 s
        robot.restarts.append(robot.now)
        blank_until[0] = robot.now + 40

    robot.recovery.driver.restart = restart
    robot.recovery.retried_at = robot.now - camera_recovery.STUCK_RETRY_SECONDS
    retried = robot.now + 1
    for _ in range(600):
        robot.sending = {"torso", "wrist_left", "wrist_right"} if robot.now >= blank_until[0] else set()
        robot.run(1)
    # The hourly one, and once its blank outlasted the settle time one for the silence: then frames, and nothing more.
    assert robot.restarts == [retried, retried + 36] and robot.said()["state"] == "stuck"
    assert robot.recovery.retried_at == retried
