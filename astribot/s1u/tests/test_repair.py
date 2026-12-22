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
import host  # noqa: E402
import power  # noqa: E402
import power_service  # noqa: E402
import repair  # noqa: E402
from robots import power_of  # noqa: E402

STUCK = {"rlark.io/camera-state": "stuck", "rlark.io/self-check-state": "failed"}
GOOD = {"rlark.io/camera-state": "ok", "rlark.io/self-check-state": "ok"}
CAMERAS = {"rlark.io/cameras": json.dumps({"cameras": {"head": {"state": "absent", "last_result": "no USB device",
                                                                 "diagnosis": "not on the USB"}}})}


class Clock:
    def __init__(self):
        self.now = 1795000000.0

    def __call__(self):
        return self.now


@pytest.fixture(autouse=True)
def no_power_off_wait(monkeypatch):
    monkeypatch.setattr(power, "POWER_OFF_SECONDS", 0.0)


def robot(tmp_path, refused=""):
    """A robot ready, its vendor's services answering by changing its codes at once."""
    calls = []
    service = power_of(None, tmp_path)

    def call(name, value):
        calls.append((name.rsplit("/", 1)[1], value))
        codes = {"power_command": "12000000" if value else "", "driver_command": "12000000,13000000" if value else "12000000"}
        if name.endswith(("power_command", "driver_command")):
            service.receive(codes[name.rsplit("/", 1)[1]])
        return True, "ok"

    service.call = call
    service.receive("12000000,13000000")
    clock, events = Clock(), []
    pipeline = repair.Repair(service, lambda: calls.append(("cameras", True)), lambda *event: events.append(event),
                             lambda: refused, tmp_path / "repair.json", tmp_path / "repairs.jsonl", wall=clock,
                             sleep=lambda seconds: None)
    service.repair = pipeline
    return service, pipeline, clock, calls, events


def finish(pipeline):
    """The step's thread done."""
    for _ in range(500):
        if pipeline.now["phase"] != "acting":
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
    service.node.update(labels={power.CLAIM: "run-a"})
    service.mirror()
    assert power_service.repair_refusal(service) == ""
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
    monkeypatch.setattr(power, "RELEASE_SECONDS", 0.0)
    (tmp_path / "in-use").mkdir()
    (tmp_path / "in-use" / host.DEVICE_MARK).write_text("a session of Run run-a is being admitted to the device layer")
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    assert pipeline.now["steps"][0]["result"] == "done" and calls[:2] == [("driver_command", False), ("driver_command", True)]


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
    monkeypatch.setattr(repair, "VENDOR_CONFIG", tmp_path)
    monkeypatch.setattr(repair, "LIMIT_KEPT", tmp_path / "limit-kept.json")
    (tmp_path / "astribot_arm_right.yaml").write_text("arm_name: astribot_arm_right\n" + ARM)
    errors = tmp_path / "driver-log" / "error"
    errors.mkdir(parents=True)
    monkeypatch.setattr(power, "DRIVER_LOG", tmp_path / "driver-log")
    (errors / "log_error_2026_12_10_14_35.log").write_text(
        "[2026-12-10 14:35:01.075584][error][1747021][astribot_controller.cpp:2236] astribot_arm_right joint 5 "
        "0.8601082286987305 0.858668180480957 joint encoder position out of limit\n")
    ended = power_of(None, tmp_path)
    ended.ended()  # what the driver ended on, from its start's error log
    assert ended.past_limit == ("astribot_arm_right", 5, 0.8601082286987305)
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.past_limit = ended.past_limit
    seen = []

    class Pose:
        moving, report, waiting = False, None, ""

        def check(self, take):
            seen.append((tmp_path / "astribot_arm_right.yaml").read_text())
            return 200, dict(before=time.monotonic() + 3)

        def start(self, before, take):
            assert take
            self.report = dict(phase="arrived", reason="")
            return 202, dict(moving=True)

        def halt(self, why):
            pass

    service.pose = Pose()
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(GOOD, {})
    finish(pipeline)
    step = pipeline.now["steps"][0]
    assert (step["step"], step["result"]) == ("limit", "done") and "joint 5 at 0.860" in pipeline.now["cause"]
    assert "- 2.37\n- 0.960\n- 1.55\njoint_lower_position" in seen[0]  # widened while it moved home
    assert (tmp_path / "astribot_arm_right.yaml").read_text() == "arm_name: astribot_arm_right\n" + ARM
    assert not (tmp_path / "limit-kept.json").exists() and calls[-1] == ("driver_command", True)
    # Stopped under the step: the next start of the service puts the vendor's file back.
    (tmp_path / "astribot_arm_right.yaml").write_text("widened")
    (tmp_path / "limit-kept.json").write_text(json.dumps(dict(path=str(tmp_path / "astribot_arm_right.yaml"), text=ARM)))
    robot(tmp_path)
    assert (tmp_path / "astribot_arm_right.yaml").read_text() == ARM and not (tmp_path / "limit-kept.json").exists()


def test_each_step_in_turn_while_the_fault_stays_then_the_call(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    assert calls == [("driver_command", False), ("driver_command", True), ("cameras", True)]
    step = pipeline.now["steps"][0]
    assert pipeline.now["phase"] == "verifying" and step["step"] == "driver" and step["result"] == "done"
    assert "not on the USB" in step["evidence"] and events[0][0] == "RepairStarted"
    clock.now += repair.MIN_VERIFY_SECONDS - 1
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now["phase"] == "verifying"  # the cameras have not had their time
    clock.now += repair.VERIFY_SECONDS
    del calls[:]
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    assert calls == [("driver_command", False), ("power_command", False), ("power_command", True),
                     ("driver_command", True), ("cameras", True)]
    assert [step["step"] for step in pipeline.now["steps"]] == ["driver", "power"]
    assert pipeline.now["steps"][0]["verdict"].startswith("fault remains")
    clock.now += repair.VERIFY_SECONDS
    del calls[:]
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    assert calls[-1] == ("reboot_command", True) and pipeline.now["steps"][-1]["result"] == "reboot asked"
    clock.now += repair.REBOOT_VERIFY_SECONDS
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now["phase"] == "called" and pipeline.calling() and events[-1][0] == "RepairCalled"
    assert not (tmp_path / "repairs.jsonl").exists()  # not ended yet
    # Someone at the robot mended it: the call ends, the pipeline logged once.
    pipeline.tick(GOOD, {})
    assert pipeline.now["phase"] == "repaired" and not pipeline.calling()
    logged = [json.loads(line) for line in (tmp_path / "repairs.jsonl").read_text().splitlines()]
    assert len(logged) == 1 and [step["step"] for step in logged[0]["steps"]] == ["driver", "power", "reboot", "call"]
    assert [brief["phase"] for brief in pipeline.now["history"]] == ["repaired"]


def test_a_robot_whose_restart_was_asked_for_is_kept_down_until_it_goes_down(tmp_path):
    gone = {"rlark.io/cameras": json.dumps({"cameras": {"head": {"state": "absent", "step": 3, "last_result": repair.BEYOND_DRIVER[0]}}})}
    service, pipeline, clock, calls, events = robot(tmp_path)
    waited = []

    def sleep(seconds):
        if seconds == repair.REBOOT_SECONDS:
            service.converge("ready", 0.0, dict(kind=""))
            waited.append((service.waiting, calls[-1]))
            # The x86 goes down here: the next service judges the step as asked for.
            again = repair.Repair(service, lambda: None, lambda *event: None, lambda: "", tmp_path / "repair.json",
                                  tmp_path / "repairs.jsonl", wall=clock)
            waited.append((again.now["phase"], again.now["steps"][-1]["result"]))

    pipeline.sleep = sleep
    pipeline.tick(STUCK, gone)  # the reboot at once
    finish(pipeline)
    assert waited == [("repair: reboot", ("reboot_command", True)), ("verifying", "reboot asked")]
    assert service.repairing == ""  # not gone down in time: brought up again


def test_a_driver_that_never_stays_up_is_power_cycled_by_the_pipeline(tmp_path):
    """An EtherCAT timeout (vendor code 12280000) ends the driver within a second of every start: the convergence's
    restarts never help, a power cycle does. After DRIVER_ATTEMPTS starts the pipeline begins at the power step."""
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.tried, service.attempts = "driver_on", repair.DRIVER_ATTEMPTS - 1
    pipeline.tick(GOOD, {})
    assert pipeline.now["phase"] == "idle"  # still the convergence's to retry
    service.attempts += 1
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(GOOD, {})
    finish(pipeline)
    assert pipeline.now["cause"] == repair.DRIVER_DOWN and [step["step"] for step in pipeline.now["steps"]] == ["power"]
    assert calls[:3] == [("driver_command", False), ("power_command", False), ("power_command", True)]
    service.tried = None  # the driver stayed up for STEADY_SECONDS
    clock.now += repair.MIN_VERIFY_SECONDS
    pipeline.tick(GOOD, {})
    assert pipeline.now["phase"] == "repaired"


def test_repaired_by_a_step_and_a_fault_soon_after_goes_on_from_the_next(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    clock.now += repair.MIN_VERIFY_SECONDS
    checked = {"rlark.io/self-check": json.dumps({"checked_at": clock.now, "failed": []})}
    pipeline.tick(GOOD, checked)
    assert pipeline.now["phase"] == "repaired" and events[-1][0] == "Repaired"
    clock.now += 60
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now["steps"][0]["step"] == "power"
    finish(pipeline)


def test_a_self_check_that_has_not_run_again_is_waited_for(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    failed = {"rlark.io/camera-state": "ok", "rlark.io/self-check-state": "failed"}
    pipeline.tick(failed, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(failed, {})
    finish(pipeline)
    clock.now += repair.MIN_VERIFY_SECONDS + 1
    pipeline.tick(failed, {"rlark.io/self-check": json.dumps({"checked_at": clock.now - 100})})
    assert pipeline.now["phase"] == "verifying"
    pipeline.tick(GOOD, {"rlark.io/self-check": json.dumps({"checked_at": clock.now})})
    assert pipeline.now["phase"] == "repaired"


def test_a_self_check_failed_while_the_robot_was_refused_runs_again_before_a_step(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    refused = ["emergency stop"]
    pipeline.refusal = lambda: refused[0]
    failed = {"rlark.io/camera-state": "ok", "rlark.io/self-check-state": "failed"}
    stale = {"rlark.io/self-check": json.dumps({"checked_at": clock.now - 30})}
    pipeline.tick(failed, stale)
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(failed, stale)
    assert pipeline.now["waiting"] == "emergency stop"
    refused[0] = ""
    clock.now += 1
    pipeline.tick(failed, stale)
    assert pipeline.now["waiting"].startswith("the self-check runs again") and not calls
    pipeline.tick(failed, {"rlark.io/self-check": json.dumps({"checked_at": clock.now})})
    finish(pipeline)
    assert pipeline.now["steps"][0]["step"] == "driver"


def test_transient_hardware_fault_does_not_start_repair(tmp_path, monkeypatch):
    monkeypatch.setattr(power, "FAULT_SECONDS", 0.0)  # the repair's own persistence, on its clock
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.receive("12000000,13000000,12210000")
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS - 1
    pipeline.tick(GOOD, {})
    assert pipeline.now["phase"] == "idle" and not calls
    service.receive("12000000,13000000")
    pipeline.tick(GOOD, {})
    service.receive("12000000,13000000,12210000")
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(GOOD, {})
    finish(pipeline)
    assert pipeline.now["phase"] == "verifying" and pipeline.now["steps"][0]["step"] == "driver"


def test_the_drivers_warning_is_no_fault(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.receive("12000000,13000000,12260000")
    assert service.state()["errors"] == [] and service.state()["warnings"] == ["12260000"] and service.state()["ready"]
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(GOOD, {})
    assert pipeline.now["phase"] == "idle" and service.summary() == "ready" and not calls


def test_nothing_while_in_use_and_a_robot_not_wanted_ready_calls_at_once(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path, refused="in use (fleet-station: Run r1)")
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now["phase"] == "waiting" and pipeline.now["waiting"].startswith("in use") and not calls
    pipeline.tick(GOOD, {})
    assert pipeline.now["phase"] == "repaired"
    service.desired = "off"
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now["phase"] == "called" and not calls
    assert [(step["step"], step["result"]) for step in pipeline.now["steps"]] == [
        ("driver", "skipped: wanted off"), ("call", "called")]


def test_a_camera_still_on_its_own_ladder_is_no_fault_and_a_press_waits_for_a_step(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    assert pipeline.fault({"rlark.io/camera-state": "recovering", "rlark.io/self-check-state": "failed"}) == ""
    service.repairing = "driver"
    status, body = service.act("driver_on")
    assert status == 409 and body["reason"] == "repairing: driver"
    service.converge("ready", 0.0, dict(kind=""))
    assert service.waiting == "repair: driver"


def test_a_step_under_way_when_the_service_restarted_is_judged(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.now.update(phase="acting", steps=[dict(step="reboot", at=clock.now, ended_at=None, result="", evidence="")])
    pipeline.save()
    again = repair.Repair(service, lambda: None, lambda *event: None, lambda: "", tmp_path / "repair.json",
                          tmp_path / "repairs.jsonl", wall=clock)
    assert again.now["phase"] == "verifying" and again.now["steps"][0]["ended_at"] == clock.now


def test_cameras_still_recovering_when_the_time_is_up_are_no_repair(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.tick(STUCK, CAMERAS)
    finish(pipeline)
    clock.now += repair.VERIFY_SECONDS
    recovering = {"rlark.io/camera-state": "recovering", "rlark.io/self-check-state": "failed"}
    pipeline.tick(recovering, {})
    finish(pipeline)
    assert [step["step"] for step in pipeline.now["steps"]] == ["driver", "power"]
    assert pipeline.now["steps"][0]["verdict"] == "fault remains: cameras still without frames"
    assert pipeline.last is None  # nothing repaired it: a later fault starts from the first step


def test_a_call_ended_at_rlark_is_quiet_and_the_fault_stays_marked(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.desired = "off"
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.calling()
    pipeline.acknowledge()
    assert pipeline.now["phase"] == "acknowledged" and not pipeline.calling() and events[-1][0] == "RepairCallAcknowledged"
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.now["phase"] == "acknowledged"  # no new pipeline while the same fault stays
    pipeline.tick(GOOD, {})
    assert pipeline.now["phase"] == "repaired"
    pipeline.tick(STUCK, CAMERAS)
    assert pipeline.calling()  # a fault after it calls again


def test_a_camera_off_the_orins_usb_is_no_matter_of_the_driver_or_the_motors():
    gone = {"rlark.io/cameras": json.dumps({"cameras": {
        "head": {"state": "absent", "step": 3, "last_result": "Orin 的 USB 上没有这路相机（camera_info.json 的序列号），hub 端口断电重上也没回来"},
        "torso": {"state": "ok", "step": 0, "last_result": None}}})}
    assert repair.beyond_driver(gone) and not repair.beyond_driver(CAMERAS)
    stalled = json.loads(gone["rlark.io/cameras"])
    stalled["cameras"]["torso"] = {"state": "stale", "step": 3, "last_result": "相机需要断电或 USB 复位"}
    assert not repair.beyond_driver({"rlark.io/cameras": json.dumps(stalled)})
    service, pipeline, clock, calls, events = robot(tmp_path := __import__("pathlib").Path(__import__("tempfile").mkdtemp()))
    pipeline.tick(STUCK, gone)
    finish(pipeline)
    assert [step["step"] for step in pipeline.now["steps"]] == ["reboot"]  # neither the driver's step nor the motors'


def test_a_vendor_control_process_that_does_not_answer_is_rebooted_for(tmp_path):
    service, pipeline, clock, calls, events = robot(tmp_path)
    service.pose = types.SimpleNamespace(waiting="control_unknown")
    pipeline.tick(GOOD, {})
    clock.now += repair.FAULT_PERSIST_SECONDS
    pipeline.tick(GOOD, {})
    finish(pipeline)
    assert pipeline.now["cause"] == repair.CONTROL_GONE and [step["step"] for step in pipeline.now["steps"]] == ["reboot"]


def test_a_fault_that_comes_back_after_a_call_is_called_again_and_nothing_is_cycled(tmp_path):
    """s1u-291 12-03: a hardware code that came and went made each return start the steps anew, rebooting the robot."""
    service, pipeline, clock, calls, events = robot(tmp_path)
    pipeline.now["next"] = repair.STEPS.index("call")
    pipeline.begin("hardware errors 12230800", repair.STEPS.index("call"), CAMERAS)
    assert pipeline.now["phase"] == "called"
    pipeline.tick(GOOD, {})  # the code is gone for a moment
    assert pipeline.now["phase"] == "repaired"
    clock.now += repair.REPEAT_SECONDS - 60
    del calls[:]
    pipeline.tick(STUCK, CAMERAS)  # back: called at once
    assert pipeline.now["phase"] == "called" and [step["step"] for step in pipeline.now["steps"]] == ["call"] and not calls
