"""Exercise roll-call sequencing and recovery with a fake S1U hardware adapter."""

from pathlib import Path
import sys
import threading
import time
from types import SimpleNamespace
import uuid

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "device"))
import roll_call  # noqa: E402
from robot import Node  # noqa: E402
from roll_call_record import UnderWay  # noqa: E402


class FakePose:
    def __init__(self):
        labels = {"rlark.io/robot-holder": "rlark", "rlark.io/robot-id": "S1U-336"}
        node = Node(labels=labels, metadata={"uid": "node-a"})
        self.robot, self.roll_call = SimpleNamespace(node=node, changed=threading.Event()), UnderWay()
        self.station_refusal = lambda: ""
        self.mover = SimpleNamespace(moving=False, report=None, stop=self.stop_moving)
        self.starts, self.stops = 0, 0
        self.blocked = ""

    def refusal(self, take):
        assert take  # a person's roll call takes the robot from its Run
        return self.blocked

    def check(self, take):
        assert take
        return 200, {"before": time.monotonic() + 1}

    def begin(self, before, take):
        assert take and before > time.monotonic()
        self.starts += 1
        self.mover.moving, self.mover.report = True, {"phase": "moving"}
        return 202, {}

    def arrive(self, phase="arrived"):
        self.mover.report = {"phase": phase}
        self.mover.moving = False

    def stop_moving(self, reason):
        self.stops += 1
        self.arrive("stopped")


class FakeAdapter:
    def __init__(self):
        self.calls, self.ready, self.stopped, self.speaking = [], True, True, False
        self.nodding = True
        self.lamp_acknowledged = True

    def available(self):
        return self.ready

    def __call__(self, action, operation, **fields):
        self.calls.append((action, operation["request_id"], fields))
        if action == "check":
            return {"ready": self.ready}
        if action == "status":
            return {"nodding": self.nodding, "signaling": self.lamp_acknowledged, "speaking": self.speaking}
        if action == "stop":
            return {"stopped": self.stopped}
        return {}

    def actions(self):
        return [entry[0] for entry in self.calls if entry[0] != "status"]


def roll_call_of(pose, path, adapter):
    return roll_call.RollCall(pose, lambda: pose.station_refusal(), path, adapter)


def eventually(check):
    until = time.monotonic() + 3
    while time.monotonic() < until:
        if check():
            return
        time.sleep(.002)
    pytest.fail("operation did not reach the expected state")


@pytest.fixture
def robot(tmp_path, monkeypatch):
    assert roll_call.SPEAK_INTERVAL == 5
    monkeypatch.setattr(roll_call, "POLL", .005)
    monkeypatch.setattr(roll_call, "SPEAK_INTERVAL", .045)
    pose, adapter = FakePose(), FakeAdapter()
    operation = roll_call_of(pose, tmp_path / "roll-call.db", adapter)
    threading.Thread(target=operation.serve, daemon=True).start()
    return pose, adapter, operation


def request(operation, action, id, **fields):
    return operation.request(dict(action=action, request_id=id, node_uid="node-a", robot_id="S1U-336", **fields))


def start(operation, id):
    status, reply = request(operation, "roll_call_check", id)
    assert status == 200
    return request(operation, "roll_call", id, before=reply["before"])


@pytest.mark.parametrize("metadata", [{"uid": "node-b"}, {}])
def test_a_permit_starts_nothing_once_the_node_was_replaced_or_deleted(robot, metadata):
    pose, adapter, operation = robot
    id = str(uuid.uuid4())
    permit = request(operation, "roll_call_check", id)[1]["before"]
    pose.robot.node.metadata = metadata
    for action in ("roll_call", "roll_call_check"):
        assert request(operation, action, id, before=permit) == (409, {"reason": "robot_identity_changed"})
    assert pose.starts == 0 and adapter.actions() == ["check"]


def test_home_then_nodding_with_the_lamp_and_repeated_speech_until_closed(robot):
    pose, adapter, operation = robot
    id = str(uuid.uuid4())
    assert start(operation, id)[0] == 202
    assert request(operation, "roll_call_check", id)[1]["phase"] == "homing"
    assert adapter.actions() == ["check"]
    pose.arrive()
    eventually(lambda: adapter.actions().count("speak") == 2)
    assert adapter.actions() == ["check", "nod", "signal", "speak", "speak"]
    assert all(fields == {"text": "S1U-336，我在"} for action, _, fields in adapter.calls if action == "speak")
    adapter.speaking = True
    time.sleep(.11)
    assert adapter.actions().count("speak") == 2
    assert request(operation, "roll_call_stop", id)[0] == 202
    eventually(lambda: operation.under_way.current["phase"] == "closed")
    assert adapter.actions()[-1] == "stop" and pose.starts == 1
    assert request(operation, "roll_call_check", id)[1]["phase"] == "closed"


@pytest.mark.parametrize("stage", ["homing", "nodding"])
def test_close_interrupts_each_stage_before_the_voice(robot, stage):
    pose, adapter, operation = robot
    id = str(uuid.uuid4())
    adapter.lamp_acknowledged = False  # the nod starts; the lamp never lights
    assert start(operation, id)[0] == 202
    if stage != "homing":
        pose.arrive()
    eventually(lambda: operation.under_way.current["phase"] == stage)
    assert request(operation, "roll_call_stop", id)[1]["phase"] == "stopping"
    eventually(lambda: operation.under_way.current["phase"] == "closed")
    assert "speak" not in adapter.actions()
    assert bool(pose.stops) == (stage == "homing")


def test_speech_waits_for_the_lamp_bridge_acknowledgment(robot):
    pose, adapter, operation = robot
    request_id = str(uuid.uuid4())
    adapter.lamp_acknowledged = False
    assert start(operation, request_id)[0] == 202
    assert adapter.calls[0][2] == {"text": "S1U-336，我在"}
    pose.arrive()
    eventually(lambda: any(action == "status" for action, _, _ in adapter.calls))
    assert "speak" not in adapter.actions()
    adapter.lamp_acknowledged = True
    eventually(lambda: "speak" in adapter.actions())
    request(operation, "roll_call_stop", request_id)
    eventually(lambda: operation.under_way.current["phase"] == "closed")


def test_accepts_registered_s1u_numbers_with_underscores(robot):
    pose, adapter, operation = robot
    pose.robot.node.labels["rlark.io/robot-id"] = "s1u_083"
    status, _ = operation.request(dict(action="roll_call_check", request_id=str(uuid.uuid4()),
                                       node_uid="node-a", robot_id="s1u_083"))
    assert status == 200
    assert adapter.calls[0][2] == {"text": "s1u_083，我在"}
    assert pose.starts == 0


def test_unavailable_adapter_and_loss_of_control_block_motion(robot):
    pose, adapter, operation = robot
    adapter.ready = False
    id = str(uuid.uuid4())
    assert request(operation, "roll_call_check", id)[1]["reason"] == "roll_call_unavailable"
    assert pose.starts == 0
    adapter.ready, adapter.lamp_acknowledged = True, False
    assert start(operation, id)[0] == 202
    pose.arrive()
    eventually(lambda: "nod" in adapter.actions())
    pose.blocked = "estop"
    eventually(lambda: operation.under_way.current["phase"] == "failed")
    assert operation.under_way.current["reason"] == "estop" and "speak" not in adapter.actions()


def test_a_start_moves_the_robot_only_with_the_permit_its_own_check_gave(robot):
    pose, _, operation = robot
    id, other = str(uuid.uuid4()), str(uuid.uuid4())
    before = request(operation, "roll_call_check", id)[1]["before"]
    for asked, permit in ((other, before), (id, before + 1), (id, None), (id, True), (id, float("nan"))):
        assert request(operation, "roll_call", asked, before=permit) == (409, {"reason": "expired"})
    assert pose.starts == 0
    assert request(operation, "roll_call", id, before=before)[0] == 202


def test_a_malformed_request_is_refused(robot):
    pose, adapter, operation = robot
    id = str(uuid.uuid4())
    invalid = (400, {"reason": "invalid_roll_call_request"})
    for action in ("roll_call_check", "roll_call", "roll_call_status", "roll_call_stop"):
        for request_id, node_uid in ((None, "node-a"), ("not-a-uuid", "node-a"), (id, ""), (id, None)):
            assert operation.request(dict(action=action, request_id=request_id, node_uid=node_uid)) == invalid
    assert request(operation, "roll_call_stop", "") == invalid
    for robot_id, reason in ((None, "missing_robot_id"), ("", "missing_robot_id"), (336, "robot_identity_changed"),
                             ("S1U 336", "robot_identity_changed")):
        body = dict(action="roll_call_check", request_id=id, node_uid="node-a", robot_id=robot_id)
        assert operation.request(body) == (409, {"reason": reason})
    assert not adapter.calls and pose.starts == 0


def test_a_station_someone_works_at_takes_no_roll_call(robot):
    pose, adapter, operation = robot
    pose.station_refusal = lambda: "station_unavailable"
    refused = request(operation, "roll_call_check", str(uuid.uuid4()))
    assert refused == (409, {"reason": "station_unavailable"}) and not adapter.calls


def test_a_nod_that_ends_by_itself_ends_the_roll_call(robot):
    pose, adapter, operation = robot
    id = str(uuid.uuid4())
    assert start(operation, id)[0] == 202
    pose.arrive()
    eventually(lambda: "speak" in adapter.actions())
    adapter.nodding = False
    eventually(lambda: operation.under_way.current["phase"] == "failed")


def test_delayed_stop_cannot_cancel_a_new_operation(robot):
    pose, adapter, operation = robot
    old, new = str(uuid.uuid4()), str(uuid.uuid4())
    assert request(operation, "roll_call_stop", old)[1]["phase"] == "closed"
    assert request(operation, "roll_call_check", old)[1]["phase"] == "closed"
    assert start(operation, new)[0] == 202
    assert request(operation, "roll_call_stop", old)[1]["phase"] == "closed"
    assert operation.under_way.current["phase"] == "homing" and pose.starts == 1
    request(operation, "roll_call_stop", new)
    eventually(lambda: operation.under_way.current["phase"] == "closed")


def test_failed_stop_keeps_the_operation_active_until_the_adapter_confirms(robot):
    pose, adapter, operation = robot
    id = str(uuid.uuid4())
    assert start(operation, id)[0] == 202
    pose.arrive()
    eventually(lambda: "speak" in adapter.actions())
    adapter.stopped = False
    request(operation, "roll_call_stop", id)
    eventually(lambda: operation.under_way.current["phase"] == "stop_unconfirmed")
    assert request(operation, "roll_call_check", str(uuid.uuid4()))[1]["reason"] == "roll_call_busy"
    adapter.stopped = True
    eventually(lambda: operation.under_way.current["phase"] == "closed")


def test_restart_stops_the_original_operation_and_never_replays_motion(tmp_path):
    path = tmp_path / "roll-call.db"
    pose, adapter = FakePose(), FakeAdapter()
    first = roll_call_of(pose, path, adapter)
    id, late = str(uuid.uuid4()), str(uuid.uuid4())
    assert start(first, id)[0] == 202
    request(first, "roll_call_stop", late)  # a newer tombstone must not hide the active operation on recovery
    first.operations.db.close()
    second = roll_call_of(FakePose(), path, adapter)
    threading.Thread(target=second.serve, daemon=True).start()
    eventually(lambda: second.under_way.current["phase"] == "failed")
    assert second.under_way.current["reason"] == "service_restarted"
    assert adapter.actions() == ["check", "stop"]
    assert request(second, "roll_call_check", id)[1]["phase"] == "failed"
