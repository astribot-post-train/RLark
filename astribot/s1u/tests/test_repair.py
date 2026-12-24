"""The repair pipeline (astribot/s1u/device/repair.py): driver, power, reboot, call, one after another while the
fault stays, each recorded; a Run that holds the robot is taken from it meanwhile; kept through a restart of the service."""
import json
import types
import sys
import time

import pytest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "device"))
import camera_reasons  # noqa: E402
import camera_recovery  # noqa: E402
import convergence  # noqa: E402
import fault  # noqa: E402
import host  # noqa: E402
import limit_step  # noqa: E402
import monitor  # noqa: E402
import motors  # noqa: E402
import power_service  # noqa: E402
import repair  # noqa: E402
import repair_record  # noqa: E402
from robot import CLAIM, REPAIR  # noqa: E402
from robots import power_of  # noqa: E402

STUCK = {"rlark.io/camera-state": "stuck", "rlark.io/self-check-state": "failed"}
GOOD = {"rlark.io/camera-state": "ok", "rlark.io/self-check-state": "ok"}


def reported(**cameras):
    """The Node's annotation of the ``cameras``, each with what it says beside a record's defaults."""
    return {"rlark.io/cameras": json.dumps({"cameras": {
        view: dict(vars(camera_recovery.Record()), **camera) for view, camera in cameras.items()}})}


CAMERAS = reported(head=dict(state="absent", last_result="no USB device", diagnosis="not on the USB"))


class Clock:
    def __init__(self):
        self.now = 1795000000.0

    def __call__(self):
        return self.now


@pytest.fixture(autouse=True)
def no_power_off_wait(monkeypatch):
    monkeypatch.setattr(monitor, "POWER_OFF_SECONDS", 0.0)


def pipeline_of(service, directory, wall, restart_cameras=lambda: None, event=lambda *event: None,
                refusal=lambda: ""):
    """The repair of ``service``'s robot, on the record in ``directory``, by the clock ``wall``."""
    record = repair_record.Record(directory / "repair.json", directory / "repairs.jsonl", service.robot.desired, wall)
    return repair.Repair(service.robot, service.pose, service.convergence, record, restart_cameras, event, refusal,
                         sleep=lambda seconds: None)


def robot(tmp_path, refused=""):
    """A robot ready, its vendor's services answering by changing its codes at once."""
    calls = []
    service = power_of(None, tmp_path)

    def call(name, value):
        calls.append((name.rsplit("/", 1)[1], value))
        codes = {"power_command": "12000000" if value else "", "driver_command": "12000000,13000000" if value else "12000000"}
        if name.endswith(("power_command", "driver_command")):
            service.robot.monitor.receive(codes[name.rsplit("/", 1)[1]])
        return True, "ok"

    service.robot.call = call
    service.robot.monitor.receive("12000000,13000000")
    clock, events = Clock(), []
    pipeline = pipeline_of(service, tmp_path, clock, restart_cameras=lambda: calls.append(("cameras", True)),
                           event=lambda *event: events.append(event), refusal=lambda: refused)
    service.repair, service.convergence.driver_refusal = pipeline, pipeline.record.driver_refusal
    return service, pipeline, clock, calls, events


def fault_of(service, labels, annotations):
    return fault.fault_of(service.robot.monitor, service.pose.home, service.convergence.up, labels, annotations)


def clear(pipeline, clock, annotations={}):
    """No fault for as long as ends a call."""
    pipeline.tick(GOOD, annotations)
    clock.now += repair.CLEAR_SECONDS
    pipeline.robot.monitor.receive(",".join(pipeline.robot.monitor.codes))  # the monitor still speaks
    pipeline.tick(GOOD, annotations)


def camera(reason, view="head", state="absent"):
    """A camera its ladder gave up for ``reason`` (camera_reasons.Reason)."""
    return reported(**{view: dict(state=state, step=3, last_result=reason.text, reason=reason.code)})


def codes(service, pipeline, clock, *errors):
    """The vendor's ``errors`` for as long as makes them a fault."""
    service.robot.monitor.receive(",".join(("12000000",) + errors))
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(GOOD, {})


def finish(pipeline):
    """The step's thread done."""
    for _ in range(500):
        if pipeline.now.phase != "acting":
            return
        time.sleep(0.01)
    raise AssertionError("the step did not end")


def test_a_step_takes_the_robot_from_its_run_and_gives_it_back(tmp_path, monkeypatch):
    """User 12-10: a Run that holds or uses the robot is no reason to wait. The step withholds its claim from the device
    layer, waits for the session to be released, repairs, and gives the claim back."""
    monkeypatch.setattr(host, "CLAIM_FILE", tmp_path / "claim")
    monkeypatch.setattr(host, "IN_USE", tmp_path / "in-use")
    monkeypatch.setattr(host, "MAINTENANCE", tmp_path / "maintenance")
    (tmp_path / "in-use").mkdir()
    (tmp_path / "maintenance").write_text(json.dumps(dict(kind="", until=time.time() + 600)))
    device = tmp_path / "in-use" / host.DEVICE_MARK
    device.write_text("a session of Run run-a is attached to the device layer")
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.robot.node.labels = {CLAIM: "run-a"}
    service.robot.mirror()
    assert service.repair_refusal() == ""
    seen = []
    pipeline.sleep = lambda seconds: seen.append((tmp_path / "claim").exists()) or device.unlink(missing_ok=True)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    assert seen[0] is False and calls[:2] == [("driver_command", False), ("driver_command", True)]
    assert json.loads((tmp_path / "claim").read_text()) == dict(holder="run-a")


def test_a_session_that_is_not_released_does_not_hold_up_the_step(tmp_path, monkeypatch):
    """s1u-313 12-10: a Run's session stuck being admitted kept its mark while the driver could not start; the steps
    waited for it, failed, and nothing was repaired. They go on after RELEASE_SECONDS."""
    monkeypatch.setattr(host, "IN_USE", tmp_path / "in-use")
    monkeypatch.setattr(host, "RELEASE_SECONDS", 0.0)
    (tmp_path / "in-use").mkdir()
    (tmp_path / "in-use" / host.DEVICE_MARK).write_text("a session of Run run-a is being admitted to the device layer")
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    assert pipeline.now.steps[0].result == "done" and calls[:2] == [("driver_command", False), ("driver_command", True)]


ARM = """joint_upper_position:
- 3.087
- 0.55
- 3.08
- 2.55
- 2.37
- 0.78
- 1.55
joint_lower_position:
- -1.517
- -1.517
- -1.517
- -0.0
- -2.37
- -0.78
- -1.55
"""


def test_a_joint_past_its_limit_is_widened_for_moved_home_and_put_back(tmp_path, monkeypatch):
    """s1u-313 12-10: its right wrist 0.86, past its 0.78: the driver ends at every start, a restart, a power cycle and a
    reboot leave it there. Its limit widened for the start, the robot moved home, the limit put back."""
    monkeypatch.setattr(motors, "VENDOR_CONFIG", tmp_path)
    monkeypatch.setattr(limit_step, "LIMIT_KEPT", tmp_path / "limit-kept.json")
    (tmp_path / "astribot_arm_right.yaml").write_text("arm_name: astribot_arm_right\n" + ARM)
    (tmp_path / "astribot_arm_left.yaml").write_text(ARM)
    errors = tmp_path / "driver-log" / "error"
    errors.mkdir(parents=True)
    monkeypatch.setattr(monitor, "DRIVER_LOG", tmp_path / "driver-log")
    (errors / "log_error_2026_12_10_14_35.log").write_text(
        "".join("[2026-12-10 14:35:01.075584][error][1747021][astribot_controller.cpp:2236] astribot_arm_%s joint 5 "
                "%s 0.858668180480957 joint encoder position out of limit\n" % found
                for found in (("right", 0.8601082286987305), ("left", -0.82), ("left", -0.82))))
    ended = power_of(None, tmp_path).robot.monitor
    ended.ended()  # what the driver ended on, from its start's error log
    assert ended.past_limit == [("astribot_arm_right", 5, 0.8601082286987305), ("astribot_arm_left", 5, -0.82)]
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.robot.monitor.past_limit = ended.past_limit
    seen = []

    class Pose:
        mover, home = types.SimpleNamespace(moving=False, report=None), types.SimpleNamespace(waiting="")

        def check(self, take):
            seen.extend((tmp_path / ("astribot_arm_%s.yaml" % side)).read_text() for side in ("right", "left"))
            return 200, dict(before=time.monotonic() + 3)

        def start(self, before, take):
            assert take
            self.mover.report = dict(phase="arrived", reason="")
            return 202, dict(moving=True)

    pipeline.pose = Pose()
    # Found under a call for something else: no movement while a person may be at the robot, then once.
    unanswering = camera(camera_reasons.UNANSWERING.of("2-3.2.3"))
    service.robot.monitor.past_limit = []
    pipeline.tick(STUCK, unanswering)
    assert pipeline.calling() and [step.step for step in pipeline.now.steps] == ["call"]
    service.robot.monitor.past_limit = ended.past_limit
    pipeline.tick(STUCK, dict(unanswering, **{repair.STATION_MARK: '{"mark": "repair"}'}))
    pipeline.refusal = lambda: "emergency stop"
    pipeline.tick(STUCK, unanswering)
    pipeline.refusal, service.robot.desired.state = lambda: "", "powered"
    pipeline.tick(STUCK, unanswering)
    service.robot.desired.state = "ready"
    pipeline.now.phase = "acknowledged"
    pipeline.tick(STUCK, unanswering)
    assert not calls
    pipeline.now.phase = "called"
    pipeline.tick(STUCK, unanswering)
    finish(pipeline)
    step = pipeline.now.steps[0]
    assert (step.step, step.result) == ("limit", "done") and "joint 5 at 0.860" in pipeline.now.cause
    assert "- 0.78\n- 1.55\njoint_lower_position" in seen[1] and seen[1].endswith("- -2.37\n- -0.920\n- -1.55\n")
    assert "- 2.37\n- 0.960\n- 1.55\njoint_lower_position" in seen[0]  # widened while it moved home
    assert (tmp_path / "astribot_arm_right.yaml").read_text() == "arm_name: astribot_arm_right\n" + ARM
    assert not (tmp_path / "limit-kept.json").exists() and calls[-1] == ("driver_command", True)
    assert (tmp_path / "astribot_arm_left.yaml").read_text() == ARM
    service.robot.monitor.past_limit = []
    clock.now += repair.VERIFY_SECONDS
    pipeline.tick(STUCK, unanswering)  # the camera left: called again, neither the driver nor the motors touched
    assert pipeline.calling() and [step.step for step in pipeline.now.steps] == ["limit", "call"]
    assert "停在限位以外" not in pipeline.now.part
    service.robot.monitor.past_limit = ended.past_limit
    pipeline.tick(STUCK, unanswering)
    assert pipeline.calling()  # not a second time: the call names the joints too, once
    for joint in ("右臂第 6 关节停在限位以外", "左臂第 6 关节停在限位以外", "2-3.2.3"):
        assert joint in pipeline.now.part and joint in events[-1][1]
    told = len(events)
    pipeline.tick(STUCK, unanswering)
    assert len(events) == told
    # Stopped under the step: the next start of the service puts the vendor's files back.
    monkeypatch.setattr(limit_step, "widen", lambda *_: 1 / 0)
    monkeypatch.setattr(limit_step, "put_back", lambda real=limit_step.put_back: None)
    with pytest.raises(ZeroDivisionError):
        limit_step.bring_back(service.robot, service.pose, None)
    monkeypatch.undo()
    monkeypatch.setattr(limit_step, "LIMIT_KEPT", tmp_path / "limit-kept.json")
    assert set(json.loads((tmp_path / "limit-kept.json").read_text())) == {"path", "text"}  # as the version before reads it
    for side in ("right", "left"):
        (tmp_path / ("astribot_arm_%s.yaml" % side)).write_text("widened")
    robot(tmp_path)
    assert (tmp_path / "astribot_arm_left.yaml").read_text() == ARM and not list(tmp_path.glob("limit-kept*"))
    assert (tmp_path / "astribot_arm_right.yaml").read_text() == "arm_name: astribot_arm_right\n" + ARM


def test_a_home_movement_that_is_refused_is_not_taken_for_the_last_one_that_arrived():
    pose = types.SimpleNamespace(
        moving=False, report=dict(phase="arrived", reason=""), check=lambda take: (200, dict(before=0.0)),
        start=lambda before, take: (409, dict(reason="estop")))
    with pytest.raises(RuntimeError, match="home: estop"):
        limit_step.move_home(pose, None)


@pytest.mark.parametrize("phase, reason", [("arrived", ""), ("stopped", "stop")])
def test_a_home_movement_that_started_first_is_waited_for_and_judged_by_its_own_report(phase, reason):
    """The Node's desired pose moves the robot home between the limit step's check and its start; once a person stopped
    that movement, the step starts none of its own."""
    starts = []

    def start(before, take):
        starts.append(before)
        pose.mover.moving, pose.mover.report = True, dict(phase="moving", reason="")
        return 409, dict(reason="moving")

    def ends(_):
        pose.mover.moving, pose.mover.report = False, dict(phase=phase, reason=reason)

    pose = types.SimpleNamespace(mover=types.SimpleNamespace(moving=False, report=dict(phase="arrived", reason="")),
                                 start=start, check=lambda take: (200, dict(before=0.0)))
    if phase == "arrived":
        limit_step.move_home(pose, ends)
    else:
        with pytest.raises(RuntimeError, match="home: stopped stop"):
            limit_step.move_home(pose, ends)
    assert len(starts) == 1


def test_a_joint_moved_back_by_hand_while_the_limit_step_waits_is_not_moved(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.robot.monitor.past_limit = [("astribot_arm_left", 5, 0.82)]
    pipeline.tick(STUCK, dict(CAMERAS, **{repair.STATION_MARK: '{"mark": "repair"}'}))
    assert pipeline.now.phase == "waiting" and repair.STEPS[pipeline.now.next] == "limit"
    service.robot.monitor.past_limit = []
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    assert [step.step for step in pipeline.now.steps] == ["driver"]


def test_each_step_in_turn_while_the_fault_stays_then_the_call(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    assert calls == [("driver_command", False), ("driver_command", True), ("cameras", True)]
    step = pipeline.now.steps[0]
    assert pipeline.now.phase == "verifying" and step.step == "driver" and step.result == "done"
    assert "not on the USB" in step.evidence and events[0][0] == "RepairStarted"
    clock.now += repair.MIN_VERIFY_SECONDS - 1
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now.phase == "verifying"  # the cameras have not had their time
    clock.now += repair.VERIFY_SECONDS
    del calls[:]
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    # The motors' power is no step for a camera.
    assert calls[-1] == ("reboot_command", True) and pipeline.now.steps[-1].result == "reboot asked"
    assert [step.step for step in pipeline.now.steps] == ["driver", "reboot"]
    assert pipeline.now.steps[0].verdict.startswith("fault remains")
    clock.now += repair.REBOOT_VERIFY_SECONDS
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now.phase == "called" and pipeline.calling() and events[-1][0] == "RepairCalled"
    assert not (tmp_path / "repairs.jsonl").exists()  # not ended yet
    # Someone at the robot mended it: the call ends, the pipeline logged once.
    service.robot.monitor.receive("12000000,13000000")
    pipeline.tick(GOOD, {})
    clock.now += repair.CLEAR_SECONDS - 1
    pipeline.tick(GOOD, {})
    assert pipeline.calling()  # nor does a fault that is gone for a moment
    pipeline.tick(STUCK, CAMERAS)
    clear(pipeline, clock)
    assert pipeline.now.phase == "repaired" and not pipeline.calling()
    logged = [json.loads(line) for line in (tmp_path / "repairs.jsonl").read_text().splitlines()]
    assert len(logged) == 1 and [step["step"] for step in logged[0]["steps"]] == ["driver", "reboot", "call"]
    assert [brief["phase"] for brief in pipeline.now.history] == ["repaired"]


def test_a_robot_whose_restart_was_asked_for_is_kept_down_until_it_goes_down(tmp_path):
    gone = camera(camera_reasons.NO_DEVICE)
    service, pipeline, clock, calls, events = robot(tmp_path)
    waited = []

    def sleep(seconds):
        if seconds == repair.REBOOT_SECONDS:
            service.convergence.step("ready", 0.0, dict(kind=""))
            waited.append((service.convergence.waiting, calls[-1]))
            # The x86 goes down here: the next service judges the step as asked for.
            again = pipeline_of(service, tmp_path, clock)
            waited.append((again.now.phase, again.now.steps[-1].result))

    pipeline.sleep = sleep
    pipeline.tick(STUCK, gone)  # the reboot at once
    finish(pipeline)
    assert waited == [("repair: reboot", ("reboot_command", True)), ("verifying", "reboot asked")]
    assert service.robot.repairing == ""  # not gone down in time: brought up again


def test_a_driver_that_never_stays_up_is_power_cycled_by_the_pipeline(tmp_path):
    """An EtherCAT timeout (vendor code 12280000) ends the driver within a second of every start: the convergence's
    restarts never help, a power cycle does. After DRIVER_ATTEMPTS starts the pipeline begins at the power step."""
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.convergence.up = convergence.StepUp("driver_on")
    service.convergence.up.attempts = fault.DRIVER_ATTEMPTS - 1
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "idle"  # still the convergence's to retry
    service.convergence.up.attempts += 1
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(GOOD, {})
    finish(pipeline)
    assert pipeline.now.cause == fault.DRIVER_DOWN and [step.step for step in pipeline.now.steps] == ["power"]
    assert calls[:3] == [("driver_command", False), ("power_command", False), ("power_command", True)]
    service.convergence.up = convergence.StepUp()  # the driver stayed up for STEADY_SECONDS
    clock.now += repair.MIN_VERIFY_SECONDS
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "repaired"


def test_repaired_by_a_step_and_a_fault_soon_after_goes_on_from_the_next(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    clock.now += repair.MIN_VERIFY_SECONDS
    checked = {"rlark.io/self-check": json.dumps({"checked_at": clock.now, "failed": []})}
    pipeline.tick(GOOD, checked)
    assert pipeline.now.phase == "repaired" and events[-1][0] == "Repaired"
    clock.now += repair.REPEAT_SECONDS / 2
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now.steps[0].step == "reboot"
    finish(pipeline)
    # Another fault has all its steps.
    pipeline.now.phase = "repaired"
    service.robot.monitor.receive("12000000,13000000")
    failed = {"rlark.io/camera-state": "ok", "rlark.io/self-check-state": "failed"}
    pipeline.tick(failed, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(failed, {})
    finish(pipeline)
    assert pipeline.now.steps[0].step == "driver"


def self_check(clock, *failed, round="powered"):
    return {"rlark.io/self-check": json.dumps(dict(round=round, checked_at=clock.now, failed=[dict(name=name) for name in failed]))}


@pytest.mark.parametrize("camera_state, stuck", [("recovering", {}), ("stuck", camera(camera_reasons.MISWIRED)),
                                                 ("stuck", camera(camera_reasons.NO_DEVICE))])
def test_a_driver_that_serves_no_joints_is_restarted_whatever_the_cameras_do(tmp_path, camera_state, stuck):
    """A wrist camera that came and went hid for hours that the driver had stopped serving joints: the self-check said
    so all the while, and its failure was taken for the camera's."""
    service, pipeline, clock, calls, events = robot(tmp_path)
    labels = {"rlark.io/camera-state": camera_state, "rlark.io/self-check-state": "failed"}
    pipeline.tick(labels, dict(stuck, **self_check(clock, "驱动新订阅", "相机 wrist_left")))
    clock.now += repair.FAULT_PERSIST_SECONDS
    # The camera is back for a moment: the driver's fault counts on.
    pipeline.tick(dict(labels, **{"rlark.io/camera-state": "ok"} if not stuck else {}),
                  dict(stuck, **self_check(clock, "驱动新订阅")))
    finish(pipeline)
    assert [step.step for step in pipeline.now.steps] == ["driver"]
    assert calls[:2] == [("driver_command", False), ("driver_command", True)]
    assert "self-check failed: 驱动新订阅" in pipeline.now.cause


def test_a_camera_called_for_today_does_not_keep_the_driver_from_its_restart(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.record.tried = {"camera": (repair.STEPS.index("call"), clock.now)}
    labels = {"rlark.io/camera-state": "stuck", "rlark.io/self-check-state": "failed"}
    pipeline.tick(labels, dict(CAMERAS, **self_check(clock, "驱动新订阅")))
    finish(pipeline)
    assert pipeline.now.steps[0].step == "driver"


def test_a_self_check_of_cameras_or_of_a_booting_robot_waits_for_the_cameras(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    failed = {"rlark.io/camera-state": "recovering", "rlark.io/self-check-state": "failed"}
    assert str(fault_of(service, failed, self_check(clock, "相机 head"))) == ""
    assert str(fault_of(service, failed, self_check(clock, "ROS master", round="unpowered"))) == ""
    assert str(fault_of(service, dict(failed, **{"rlark.io/camera-state": "ok"}), self_check(clock, "相机 head"))) == "self-check failed"


def test_a_self_check_that_has_not_run_again_is_waited_for(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    failed = {"rlark.io/camera-state": "ok", "rlark.io/self-check-state": "failed"}
    pipeline.tick(failed, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(failed, {})
    finish(pipeline)
    clock.now += repair.MIN_VERIFY_SECONDS + 1
    pipeline.tick(failed, {"rlark.io/self-check": json.dumps({"checked_at": clock.now - 100})})
    assert pipeline.now.phase == "verifying"
    pipeline.tick(GOOD, {"rlark.io/self-check": json.dumps({"checked_at": clock.now})})
    assert pipeline.now.phase == "repaired"


def test_a_self_check_failed_while_the_robot_was_refused_runs_again_before_a_step(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    refused = ["emergency stop"]
    pipeline.refusal = lambda: refused[0]
    failed = {"rlark.io/camera-state": "ok", "rlark.io/self-check-state": "failed"}
    stale = {"rlark.io/self-check": json.dumps({"checked_at": clock.now - 30})}
    pipeline.tick(failed, stale)
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(failed, stale)
    assert pipeline.now.waiting == "emergency stop"
    refused[0] = ""
    clock.now += 1
    pipeline.tick(failed, stale)
    assert pipeline.now.waiting.startswith("the self-check runs again") and not calls
    pipeline.tick(failed, {"rlark.io/self-check": json.dumps({"checked_at": clock.now})})
    finish(pipeline)
    assert pipeline.now.steps[0].step == "driver"


def test_transient_hardware_fault_does_not_start_repair(tmp_path, monkeypatch):
    monkeypatch.setattr(monitor, "FAULT_SECONDS", 0.0)  # the repair's own persistence, on its clock
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.robot.monitor.receive("12000000,13000000,12280000")
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS - 1
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "idle" and not calls
    service.robot.monitor.receive("12000000,13000000")
    pipeline.tick(GOOD, {})
    service.robot.monitor.receive("12000000,13000000,12280000")
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(GOOD, {})
    finish(pipeline)
    assert pipeline.now.phase == "verifying" and pipeline.now.steps[0].step == "driver"


def test_the_drivers_warning_is_no_fault(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.robot.monitor.receive("12000000,13000000,12260000")
    assert service.robot.monitor.state()["errors"] == [] and service.robot.monitor.state()["warnings"] == ["12260000"] and service.robot.monitor.state()["ready"]
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "idle" and service.robot.monitor.summary() == "ready" and not calls


def test_nothing_while_in_use_and_a_robot_not_wanted_ready_calls_at_once(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path, refused="in use (fleet-station: Run r1)")
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now.phase == "waiting" and pipeline.now.waiting.startswith("in use") and not calls
    clear(pipeline, clock)
    assert pipeline.now.phase == "repaired"
    service.robot.desired.state = "off"
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now.phase == "called" and not calls
    assert [(step.step, step.result) for step in pipeline.now.steps] == [
        ("driver", "skipped: wanted off"), ("call", "called")]


def test_a_fault_is_the_same_one_read_back_from_the_pipelines_record(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.robot.monitor.past_limit = [("astribot_arm_right", 5, 0.86)]
    service.pose.home.waiting = "control_unknown"
    service.convergence.up = convergence.StepUp("driver_on")
    service.convergence.up.attempts = fault.DRIVER_ATTEMPTS
    service.robot.monitor.receive("12000000,12230400")
    service.robot.monitor.errors_since = time.monotonic() - monitor.FAULT_SECONDS
    seen = fault_of(service, STUCK, self_check(clock, "驱动新订阅"))
    assert str(seen) == ("camera stuck; self-check failed: 驱动新订阅; hardware errors 12230400; the vendor's control process does "
                         "not answer; the driver does not stay up; astribot_arm_right joint 5 at 0.860 is past its limit")
    pipeline.record.blame(seen)
    pipeline.record.save()
    assert pipeline_of(service, tmp_path, clock).record.fault == seen
    assert seen.kinds == set(fault.KINDS) - {fault.CHECK_FAILED} and seen.kind == fault.PAST_LIMIT


def test_a_camera_still_on_its_own_ladder_is_no_fault_and_a_press_waits_for_a_step(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    assert str(fault_of(service, {"rlark.io/camera-state": "recovering", "rlark.io/self-check-state": "failed"}, {})) == ""
    service.robot.take(REPAIR, "driver")
    status, body = service.act("driver_on")
    assert status == 409 and body["reason"] == "repairing: driver"
    service.convergence.step("ready", 0.0, dict(kind=""))
    assert service.convergence.waiting == "repair: driver"


def test_a_step_under_way_when_the_service_restarted_is_judged(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.now.phase = "acting"
    pipeline.record.add_step(repair.REBOOT)
    pipeline.record.save()
    again = pipeline_of(service, tmp_path, clock)
    assert again.now.phase == "verifying" and again.now.steps[0].ended_at == clock.now


def test_cameras_still_recovering_when_the_time_is_up_are_no_repair(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    clock.now += repair.VERIFY_SECONDS
    recovering = {"rlark.io/camera-state": "recovering", "rlark.io/self-check-state": "failed"}
    pipeline.tick(recovering, {})
    finish(pipeline)
    assert [step.step for step in pipeline.now.steps] == ["driver", "reboot"]
    assert pipeline.now.steps[0].verdict == "fault remains: cameras still without frames"
    assert not pipeline.record.tried  # nothing repaired it: a later fault starts from the first step


def test_a_call_ended_at_rlark_is_quiet_and_the_fault_stays_marked(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.robot.desired.state = "off"
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.calling()
    pipeline.acknowledge()
    assert pipeline.now.phase == "acknowledged" and not pipeline.calling() and events[-1][0] == "RepairCallAcknowledged"
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now.phase == "acknowledged"  # no new pipeline while the same fault stays
    clear(pipeline, clock)
    assert pipeline.now.phase == "repaired"
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.calling()  # a fault after it calls again


def test_a_camera_off_the_orins_usb_is_no_matter_of_the_driver_or_the_motors():
    head = dict(state="absent", step=3, reason="no_device", last_result="Orin 的 USB 上没有这路相机（camera_info.json 的序列号），hub 端口断电重上也没回来")
    gone = reported(head=head, torso=dict(state="ok"))
    assert fault.all_stuck_for(gone, camera_reasons.BEYOND_DRIVER) and not fault.all_stuck_for(CAMERAS, camera_reasons.BEYOND_DRIVER)
    stalled = reported(head=head, torso=dict(state="stale", step=3, last_result="相机需要断电或 USB 复位"))
    assert not fault.all_stuck_for(stalled, camera_reasons.BEYOND_DRIVER)
    service, pipeline, clock, calls, events = robot(tmp_path := __import__("pathlib").Path(__import__("tempfile").mkdtemp()))
    pipeline.tick(STUCK, gone)
    finish(pipeline)
    assert [step.step for step in pipeline.now.steps] == ["reboot"]  # neither the driver's step nor the motors'


def test_a_vendor_control_process_that_does_not_answer_is_rebooted_for(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.pose = types.SimpleNamespace(home=types.SimpleNamespace(waiting="control_unknown"))
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(GOOD, {})
    finish(pipeline)
    assert pipeline.now.cause == fault.CONTROL_GONE and [step.step for step in pipeline.now.steps] == ["reboot"]


def test_a_fault_that_comes_back_after_a_call_is_called_again_and_nothing_is_cycled(tmp_path):
    """A camera that sends for minutes at a time: each return started the steps anew, rebooting the robot. It is the same
    fault whatever its cause says beside the camera."""
    recovering = {"rlark.io/camera-state": "recovering", "rlark.io/self-check-state": "failed"}
    service, pipeline, clock, calls, events = robot(tmp_path)

    def steps():
        """A pipeline from the camera's stall to its call, and the call's end."""
        pipeline.tick(STUCK, CAMERAS)
        for _ in range(3):
            finish(pipeline)
            clock.now += repair.REBOOT_VERIFY_SECONDS
            service.robot.monitor.receive("12000000,13000000")
            pipeline.tick(recovering, CAMERAS)
        assert pipeline.calling()
        clear(pipeline, clock)
        assert pipeline.now.phase == "repaired"
        return [step.step for step in pipeline.now.steps]

    assert steps() == ["driver", "reboot", "call"] and "without frames" in pipeline.now.history[-1]["cause"]
    ended = clock.now
    clock.now += repair.REPEAT_SECONDS
    assert steps() == ["call"] and steps() == ["call"]
    clock.now = ended + repair.REPEAT_CALLED_SECONDS  # since the steps were last tried, not since the last call
    assert steps() == ["driver", "reboot", "call"]


def test_a_camera_that_is_a_failed_self_check_by_turns_has_the_steps_once_a_day_for_each(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    ran = []
    for labels in (STUCK, dict(GOOD, **{"rlark.io/self-check-state": "failed"})) * 3:
        pipeline.tick(labels, CAMERAS)
        clock.now += repair.FAULT_PERSIST_SECONDS
        while not pipeline.calling():
            service.robot.monitor.receive("12000000,13000000")
            pipeline.tick(labels, CAMERAS)
            finish(pipeline)
            clock.now += repair.REBOOT_VERIFY_SECONDS
        ran.append([step.step for step in pipeline.now.steps])
        clear(pipeline, clock)
        pipeline = pipeline_of(service, tmp_path, clock)
    assert ran == [["driver", "reboot", "call"], ["driver", "power", "reboot", "call"]] + [["call"]] * 4


def test_a_robot_no_longer_wanted_ready_is_not_judged_repaired(tmp_path, monkeypatch):
    """Its codes go with its motors, so none of them says that the step helped."""
    monkeypatch.setattr(monitor, "FAULT_SECONDS", 0.0)
    service, pipeline, clock, calls, events = robot(tmp_path)
    codes(service, pipeline, clock, "12280000")
    finish(pipeline)
    service.robot.desired.state = "off"
    service.robot.monitor.receive("")
    clock.now += repair.VERIFY_SECONDS
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "verifying"
    service.robot.desired.state = "ready"
    clock.now += repair.VERIFY_SECONDS - 1
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "verifying"  # its time to come up
    service.robot.monitor.receive("12000000,13000000")
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "repaired"


def test_a_fault_that_the_first_step_repairs_each_time_goes_no_further(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    for _ in range(3):
        pipeline.tick(STUCK, CAMERAS)
        finish(pipeline)
        assert [step.step for step in pipeline.now.steps] == ["driver"]
        clock.now += repair.MIN_VERIFY_SECONDS
        pipeline.tick(GOOD, {})
        assert pipeline.now.phase == "repaired"
        clock.now += repair.REPEAT_SECONDS


def test_the_record_of_the_version_before_is_read(tmp_path):
    (tmp_path / "repair.json").write_text(json.dumps(dict(last=[3, Clock().now], now=dict(
        phase="repaired", cause="camera stuck", steps=[], waiting="", started_at=None, history=[]))))
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    assert pipeline.now.steps[0].step == "driver"


@pytest.fixture
def vendor(tmp_path, monkeypatch):
    """The vendor's motor map and controller configs."""
    monkeypatch.setattr(motors, "VENDOR_CONFIG", tmp_path)
    monkeypatch.setattr(motors, "MOTOR_MAP", tmp_path / "motors.yaml")
    monkeypatch.setattr(monitor, "FAULT_SECONDS", 0.0)
    motors.motor_of.cache_clear()
    (tmp_path / "motors.yaml").write_text("  robot_version: \"V1_2\"\n  slave_id_to_motor_id :\n    12: [2, 4, 1, -1, 1]\n"
                                          "    # gripper\n    15: [2, 8, 3, 1, 1]\n    16: [0, 2, 2, 1, 0]\n")
    for config, listed in (("arm_left", range(8, 15)), ("arm_right", range(7)), ("torso", (20, 21, 18, 19)), ("head", (24, 25)),
                           ("chassis", (22, 27, 23, 26)), ("gripper_left_v1", (15,)), ("gripper_right_v1", (7,))):
        (tmp_path / ("astribot_%s.yaml" % config)).write_text("motor_id_list:\n" + "".join("- %d\n" % motor for motor in listed))
    yield
    motors.motor_of.cache_clear()


def test_a_silent_motor_is_named_by_the_vendors_files(vendor, tmp_path):
    assert motors.motor_of("12230400") == "左臂第 5 关节电机驱动板（电机 12，板 3）不应答：断电后检查它的 48 V 和 CAN 插头，再换驱动板"
    assert motors.motor_of("12230800").startswith("左夹爪电机驱动板（电机 15，板 3）不应答：断电后先查夹爪一端")
    assert motors.motor_of("12210200").startswith("板 1 上序号 2 的电机不应答")  # of no part of this robot
    assert fault.hardware_fault(["12230400", "12230800"]).silent_motors == ("12230400", "12230800")
    # The board itself lost, an encoder, the driver: not a motor's.
    assert not any(seen.silent_motors for seen in (
        *map(fault.hardware_fault, (["12230400", "12234000"], ["12211000"], ["12280000"])), fault.CAMERA_STUCK))


def test_a_silent_motor_is_called_for_at_once_and_its_driver_stays_off_until_set_ready_again(vendor, tmp_path, monkeypatch):
    """It answers again for a moment: each start of the driver then homed an arm whose joint dropped out under it."""
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.convergence.step("ready.1", 0.0, dict(kind=""))
    codes(service, pipeline, clock, "12230400")
    assert pipeline.calling() and not calls and "左臂第 5 关节" in events[-1][1]
    assert power_service.power_report(service)["call_reason"].startswith("左臂第 5 关节")
    service.robot.monitor.receive("12000000")  # the code gone, and the service started anew
    again = pipeline_of(service, tmp_path, clock)
    service.repair, service.convergence.driver_refusal = again, again.record.driver_refusal
    again.tick(GOOD, {})
    assert again.calling()
    service.convergence.step("ready.1", 100.0, dict(kind=""))
    assert service.convergence.waiting.startswith("silent motor") and not calls
    status, body = service.act("bring_up")  # nor for a Run
    assert status == 409 and body["reason"].startswith("silent motor") and not calls
    # A joint that sank past its limit meanwhile is not moved either.
    service.robot.monitor.past_limit = [("astribot_arm_left", 5, 0.82)]
    again.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    again.tick(GOOD, {})
    assert again.calling() and not calls
    service.robot.monitor.past_limit = []
    clear(again, clock)
    assert again.calling()  # it shows only once the driver runs
    service.convergence.step("ready.2", 200.0, dict(kind=""))
    service.convergence.step("ready.2", 200.0 + convergence.CLOCK_WAIT_SECONDS, dict(kind=""))
    assert calls == [("driver_command", True)]
    clear(again, clock)
    assert again.now.phase == "repaired"


def test_a_motor_silent_for_a_moment_is_called_for_and_named_under_a_call_for_something_else(vendor, tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.convergence.step("ready.1", 0.0, dict(kind=""))
    unanswering = camera(camera_reasons.UNANSWERING.of("2-3.2.3"))
    pipeline.tick(STUCK, unanswering)
    assert pipeline.calling() and not pipeline.record.driver_refusal()
    for _ in range(2):
        service.robot.monitor.receive("12000000,12230400")  # shorter than FAULT_PERSIST_SECONDS
        pipeline.tick(STUCK, unanswering)
        service.robot.monitor.receive("12000000")
        pipeline.tick(STUCK, unanswering)
    assert [event[0] for event in events].count("RepairCalled") == 2 and "左臂第 5 关节" in events[-1][1]
    assert "左臂第 5 关节" in pipeline.call_reason() and "2-3.2.3" in pipeline.call_reason() and pipeline.record.driver_refusal()
    pipeline.tick(GOOD, {})  # the camera mended: only the motor is named
    pipeline.tick(GOOD, {})
    assert pipeline.now.part.startswith("左臂第 5 关节") and "camera" not in pipeline.call_reason()
    # Another one, after a person ended the call: nobody was told why the driver stays off.
    pipeline.acknowledge()
    pipeline.tick(GOOD, {})
    assert not pipeline.calling()
    service.robot.monitor.receive("12000000,12230800")
    pipeline.tick(GOOD, {})
    assert pipeline.calling() and "左夹爪" in events[-1][1]
    # Alone, and as short.
    (tmp_path / "alone").mkdir()
    service, pipeline, clock, calls, events = robot(tmp_path / "alone")
    service.robot.monitor.receive("12000000,12230400")
    pipeline.tick(GOOD, {})
    assert pipeline.calling() and pipeline.record.driver_refusal() and not calls


def test_a_driver_not_started_under_an_emergency_stop_is_no_fault(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    service.robot.monitor.receive("12000000")
    refused = ["emergency stop"]
    pipeline.refusal = lambda: refused[0]
    clock.now += repair.VERIFY_SECONDS * 2
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "verifying"
    refused[0] = ""
    clock.now += repair.VERIFY_SECONDS - 1
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "verifying"  # its time since the stop's release
    service.robot.monitor.receive("12000000,13000000")
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "repaired"


def test_a_camera_that_needs_hands_is_called_for_at_once(tmp_path):
    miswired = camera_reasons.MISWIRED.of("wrist_left", "2-1.3.3", "wrist_left", "2-1.2")
    for index, (reason, state) in enumerate(((miswired, "ok"), (camera_reasons.UNANSWERING.of("2-3.2.3"), "absent"))):
        (tmp_path / str(index)).mkdir()
        service, pipeline, clock, calls, events = robot(tmp_path / str(index))
        pipeline.tick(STUCK, camera(reason, "wrist_left", state))  # a miswired one sends now and then
        assert pipeline.calling() and not calls and pipeline.now.part == "wrist_left：" + reason.text


def test_a_step_that_leaves_the_driver_down_is_no_repair(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    service.robot.monitor.receive("12000000")
    clock.now += repair.VERIFY_SECONDS - 1
    pipeline.tick(GOOD, {})
    assert pipeline.now.phase == "verifying"
    clock.now += 1
    pipeline.tick(GOOD, {})
    finish(pipeline)
    assert pipeline.now.cause == fault.DRIVER_DOWN and [step.step for step in pipeline.now.steps] == ["driver", "power"]
