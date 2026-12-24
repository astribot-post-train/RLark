"""The S1U's power and driver (the vendor control centre's 电源 / 启动 / 重启 without its page), for the power service
(power_service.py); the whole description is astribot/docs/s1u-robot.md.

The vendor's buttons are std_srvs/SetBool calls to its system monitor (robot.SERVICES), whose services check nothing:
the page's refusals are RLark's (monitor.refusal), and every way to off is the model's: the driver stopped first, the
motors off S1U_DRIVER_STOP_SECONDS after it, so that the arms sink. monitor.py reads what the robot is, convergence.py
brings it to its desired state, the Node's label rlark.io/robot-power (off | powered | ready[.<when>]; none: ready).

A Run that uses the robot wants it ready until a person sets it again. RLark waits for no Run: a lowering, a
maintenance (the node tuner's lease /run/rlark/s1u/maintenance), a repair or a person's home press takes the robot from
the Run that holds it (its claim withheld from the device layer, Robot.mirror) and gives it back after. A restart the
holding Run asks for (rlark.io/robot-restart) runs once per id and holder (restart.py).
"""
import time

import host
from convergence import Convergence
from desired_state import DESIRED
from monitor import NotReached, refusal, unusable
from pose import Pose
from repair import STATION_MARK, Repair
from repair_record import Record
from restart import Restart
from robot import LOWERS, Robot

RAISES = ("power_on", "driver_on", "bring_up")
CALL = "rlark.io/robot-call"


class Power:
    """The parts of the service around one ``robot`` (robot.Robot), and the buttons on its socket. ``call``, ``record``
    and ``driver_stop_seconds``: the robot's, the other records beside ``record``; ``hardware_serves``: Convergence's;
    ``control_address``: the vendor's control process; ``roll_call(pose, refusal)`` makes the roll call;
    ``restart_cameras`` and ``event``: Repair's."""

    def __init__(self, call, record, driver_stop_seconds, hardware_serves, control_address, roll_call, restart_cameras,
                 event):
        self.robot = Robot(call, record, driver_stop_seconds)
        self.restart = Restart(record.with_name("restarts.json"), self.robot, self.restart_refusal)
        kept = Record(record.with_name("repair.json"), record.with_name("repairs.jsonl"), self.robot.desired)
        self.convergence = Convergence(self.robot, hardware_serves, self.own_work, kept.driver_refusal)
        # Stopped before the robot is lowered or brought up for a Run.
        self.pose = Pose(self.robot, self.restart.running, control_address,
                         lambda pose: roll_call(pose, self.roll_call_refusal))
        self.repair = Repair(self.robot, self.pose, self.convergence, kept, restart_cameras, event, self.repair_refusal)

    def act(self, action, sleep=time.sleep):
        """(HTTP status, body) of one button on the socket. A press that lowers the robot below its desired state is
        refused: the desired state is lowered at RLark. A bring_up above it is a session's."""
        if action in LOWERS and DESIRED.index(self.robot.desired.state) > DESIRED.index(LOWERS[action]):
            return 409, dict(reason="desired", desired=self.robot.desired.state, state=self.robot.monitor.state())
        if action == "bring_up":
            refused = self.session_refusal()
            if refused:
                return 409, dict(reason=refused, state=self.robot.monitor.state())
        with self.robot.lock:
            return self.press(action, sleep)

    def own_work(self):
        """What of RLark's has the robot, so that the convergence leaves it alone, or ""."""
        if self.restart.running():
            return "restart %s: %s" % (self.restart.now["id"], self.restart.now["phase"])
        return "repair: %s" % self.robot.repairing if self.robot.repairing else ""

    def session_refusal(self):
        """Why the device layer may not bring the robot up for a session, or "". The home movement is stopped: the Run
        marked the robot in use before this, so nothing starts after it."""
        if self.robot.taken(self.robot.claim()):
            # RLark takes the robot: a session admitted just before its claim was withheld does not bring it back up.
            return "taken"
        self.pose.halt("bring_up")
        return "roll_call_stop_unconfirmed" if self.pose.roll_call.active() else ""

    def busy_refusal(self, action):
        """Why ``action`` is not sent beside what RLark does with the robot now, or ""."""
        lease = host.maintenance()
        if self.robot.repairing:
            return "repairing: %s" % self.robot.repairing
        if self.restart.running():
            return "restarting"
        if action in RAISES and lease and lease["kind"]:
            return "maintenance: %s" % lease["why"]
        return self.repair.record.driver_refusal() if action in ("driver_on", "bring_up") else ""

    def repair_refusal(self):
        """Why the repair pipeline may not touch the robot now, or ""."""
        lease = host.maintenance()
        refused = unusable(self.robot.monitor.state())
        if refused:
            return refused
        if lease is None:
            return "the node tuner has not spoken since the boot"
        if lease["kind"]:
            return "maintenance: %s" % lease["why"]
        return "restart %s under way" % self.restart.now["id"] if self.restart.running() else ""

    def restart_refusal(self):
        """Why the restart a Run asked for may not touch the robot now, or ""."""
        refused = unusable(self.robot.monitor.state())
        if refused:
            return refused
        if self.robot.repairing:
            return "repair %s under way" % self.robot.repairing
        return self.repair.record.driver_refusal()

    def roll_call_refusal(self):
        """Why the robot may not answer a roll call beside what is done at its Station now, or ""."""
        annotations = self.robot.node.get("annotations", {})
        if annotations.get(STATION_MARK) or self.robot.repairing:
            return "station_unavailable"
        called = annotations.get(CALL) in ("true", "silent") or self.repair.calling()
        return "locate_call_active" if called else ""

    def press(self, action, sleep):
        """act's button, under the lock."""
        state = self.robot.monitor.state()
        refused = self.busy_refusal(action)
        if not refused and action != "bring_up":  # which waits for a silent monitor and for the motors
            refused = refusal(action, state)
        if refused:
            return 409, dict(reason=refused, state=state)
        try:
            if action == "bring_up":
                answer = self.robot.bring_up(sleep)
            elif action == "shut_down":
                answer = self.shut_down(sleep)
            else:
                answer = dict(self.robot.send(action), state=self.robot.monitor.state())
        except NotReached as failed:
            return failed.status, failed.body
        except Exception as error:  # the service is gone or failed: the operator reads why
            return 503, dict(detail="vendor service failed: %s" % error, state=self.robot.monitor.state())
        if action == "bring_up":
            self.robot.desired.use()
        return 200, answer

    def shut_down(self, sleep):
        """The driver stopped and the motors off (lower), once the session of the Run the robot is taken from is
        released."""
        self.robot.release(sleep)
        self.robot.lower(True, sleep)
        return dict(sent="shut_down", value=False, success=True, message="off", state=self.robot.monitor.state())
