"""The S1U's power and driver (the vendor control centre's 电源 / 启动 / 重启 without its page), for the power service
(power_service.py); the whole description is astribot/docs/s1u-robot.md.

The vendor's buttons are std_srvs/SetBool calls to its system monitor (SERVICES), whose services check nothing: the
page's refusals are RLark's (monitor.refusal), and every way to off is the model's: the driver stopped first, the motors
off S1U_DRIVER_STOP_SECONDS after it, so that the arms sink. monitor.py reads what the robot is, convergence.py brings
it to its desired state, the Node's label rlark.io/robot-power (off | powered | ready[.<when>]; none: ready).

A Run that uses the robot wants it ready until a person sets it again. RLark waits for no Run: a lowering, a
maintenance (the node tuner's lease /run/rlark/s1u/maintenance), a repair or a person's home press takes the robot from
the Run that holds it (its claim withheld from the device layer, mirror) and gives it back after. A restart the holding
Run asks for (rlark.io/robot-restart) runs once per id and holder (restart.py).
"""
import json
import threading
import time

import host
import kube
from convergence import Convergence
from desired_state import DESIRED, DesiredState
from monitor import POWER_OFF_SECONDS, Monitor, NotReached, refusal, unusable
from pose import Pose
from repair import STATION_MARK, Repair
from restart import Restart

SERVICES = {"power_on": ("power_command", True), "power_off": ("power_command", False),
            "driver_on": ("driver_command", True), "driver_off": ("driver_command", False),
            "restart": ("reboot_command", True)}
RAISES = ("power_on", "driver_on", "bring_up")
LOWERS = {"driver_off": "powered", "power_off": "off", "shut_down": "off", "restart": "off"}
BRING_UP_SECONDS = 60.0
SHUT_DOWN_SECONDS = 30.0
CLAIM, CALL = "rlark.io/robot-claim", "rlark.io/robot-call"


class Power:
    """The robot's desired state, the Run that holds it and the vendor's three services. ``call(service, value)``
    answers (success, message); ``record`` keeps the desired state on the host, the other records beside it;
    ``hardware_serves()``: whether the hardware's own service is there (the vendor's power_on before it, at a boot, is
    lost without a word). ``control_address``: the vendor's control process, ``roll_call``: Pose's; ``restart_cameras``,
    ``event``: Repair's."""

    def __init__(self, call, record, driver_stop_seconds, hardware_serves, control_address, roll_call, restart_cameras,
                 event):
        self.call, self.hardware_serves = call, hardware_serves
        self.changed = threading.Event()  # something the convergence goes by changed (follow)
        self.lock = threading.Lock()  # one button at a time
        self.mirroring = threading.Lock()  # the claim file is written from the watch, the convergence and the pose
        self.node = {}  # the Node as last watched: {"labels", "annotations"}, empty until it was read (watch)
        self.desired, self.monitor = DesiredState(record), Monitor(driver_stop_seconds, self.changed)
        self.restart = Restart(record.with_name("restarts.json"), self.lock, self.restart_refusal,
                               self.lower, self.bring_up)
        self.repairing = ""  # the repair pipeline's step under way: nothing else acts then
        self.repair = Repair(self, restart_cameras, event, self.repair_refusal, record.with_name("repair.json"),
                             record.with_name("repairs.jsonl"))
        self.convergence = Convergence(self, self.repair.driver_refusal)
        # Stopped before the robot is lowered or brought up for a Run.
        self.pose = Pose(self, control_address, roll_call)

    def claim(self):
        """The Run that holds the robot by its Node as last watched, or None."""
        return self.node.get("labels", {}).get(CLAIM)

    def taken(self, holder):
        """Whether RLark takes the robot from the Run ``holder`` now: a person's home press, a lowering made while it
        held the robot, a maintenance that lowers it or a step of the repair pipeline."""
        return bool(holder) and (holder == self.desired.yielded or self.convergence.leased or bool(self.repairing)
                                 or self.pose.movement.taking)

    def mirror(self):
        """The claim of the Node as last watched into CLAIM_FILE for the device layer, withheld while RLark takes the
        robot: the device layer ends the Run's session within a control tick (its robot stopped and held, its control
        handed back) and admits none of it until the claim is back."""
        holder = self.claim()
        with self.mirroring:
            if holder and not self.taken(holder):
                kube.replace(str(host.CLAIM_FILE), json.dumps(dict(holder=holder)))
            else:
                host.CLAIM_FILE.unlink(missing_ok=True)

    def send(self, action):
        service, value = SERVICES[action]
        name = "/astribot_system_monitor/" + service
        if action in LOWERS:
            self.pose.halt(action)
            self.pose.lowering = True
        success, message = self.call(name, value)
        if action == "power_off":
            self.monitor.powered_off_at = time.monotonic()
        return dict(sent=name, value=value, success=success, message=message)

    def act(self, action, sleep=time.sleep):
        """(HTTP status, body) of one button on the socket. A press that lowers the robot below its desired state is
        refused: the desired state is lowered at RLark. A bring_up above it is a session's."""
        if action in LOWERS and DESIRED.index(self.desired.state) > DESIRED.index(LOWERS[action]):
            return 409, dict(reason="desired", desired=self.desired.state, state=self.monitor.state())
        if action == "bring_up":
            refused = self.session_refusal()
            if refused:
                return 409, dict(reason=refused, state=self.monitor.state())
        with self.lock:
            return self.press(action, sleep)

    def own_work(self):
        """What of RLark's has the robot, so that the convergence leaves it alone, or ""."""
        if self.restart.running():
            return "restart %s: %s" % (self.restart.now["id"], self.restart.now["phase"])
        return "repair: %s" % self.repairing if self.repairing else ""

    def session_refusal(self):
        """Why the device layer may not bring the robot up for a session, or "". The home movement is stopped: the Run
        marked the robot in use before this, so nothing starts after it."""
        if self.taken(self.claim()):
            # RLark takes the robot: a session admitted just before its claim was withheld does not bring it back up.
            return "taken"
        self.pose.halt("bring_up")
        return "roll_call_stop_unconfirmed" if self.pose.roll_call.active() else ""

    def busy_refusal(self, action):
        """Why ``action`` is not sent beside what RLark does with the robot now, or ""."""
        lease = host.maintenance()
        if self.repairing:
            return "repairing: %s" % self.repairing
        if self.restart.running():
            return "restarting"
        if action in RAISES and lease and lease["kind"]:
            return "maintenance: %s" % lease["why"]
        return self.repair.driver_refusal() if action in ("driver_on", "bring_up") else ""

    def repair_refusal(self):
        """Why the repair pipeline may not touch the robot now, or ""."""
        lease = host.maintenance()
        refused = unusable(self.monitor.state())
        if refused:
            return refused
        if lease is None:
            return "the node tuner has not spoken since the boot"
        if lease["kind"]:
            return "maintenance: %s" % lease["why"]
        return "restart %s under way" % self.restart.now["id"] if self.restart.running() else ""

    def restart_refusal(self):
        """Why the restart a Run asked for may not touch the robot now, or ""."""
        refused = unusable(self.monitor.state())
        if refused:
            return refused
        return "repair %s under way" % self.repairing if self.repairing else self.repair.driver_refusal()

    def roll_call_refusal(self):
        """Why the robot may not answer a roll call beside what is done at its Station now, or ""."""
        annotations = self.node.get("annotations", {})
        if annotations.get(STATION_MARK) or self.repairing:
            return "station_unavailable"
        called = annotations.get(CALL) in ("true", "silent") or self.repair.calling()
        return "locate_call_active" if called else ""

    def press(self, action, sleep):
        """act's button, under the lock."""
        state = self.monitor.state()
        refused = self.busy_refusal(action)
        if not refused and action != "bring_up":  # which waits for a silent monitor and for the motors
            refused = refusal(action, state)
        if refused:
            return 409, dict(reason=refused, state=state)
        try:
            if action == "bring_up":
                answer = self.bring_up(sleep)
            elif action == "shut_down":
                answer = self.shut_down(sleep)
            else:
                answer = dict(self.send(action), state=self.monitor.state())
        except NotReached as failed:
            return failed.status, failed.body
        except Exception as error:  # the service is gone or failed: the operator reads why
            return 503, dict(detail="vendor service failed: %s" % error, state=self.monitor.state())
        if action == "bring_up":
            self.desired.use()
        return 200, answer

    def wait(self, check, seconds, sleep):
        """Whether the monitor reports a state for which ``check(state)`` holds within ``seconds``. While it is silent
        the state reads powered and driver False, which says nothing about the robot."""
        until = time.monotonic() + seconds
        while True:
            state = self.monitor.state()
            if state["monitor"] and check(state):
                return True
            if time.monotonic() >= until:
                return False
            sleep(0.1)

    def release(self, sleep):
        """Waits up to host.RELEASE_SECONDS for the device layer to end the session of the Run the robot is taken from
        (its claim withheld). RLark's work goes on after that all the same: a session stuck being admitted would hold a
        robot whose driver cannot start, and the repair would wait for ever."""
        until = time.monotonic() + host.RELEASE_SECONDS
        while host.DEVICE_MARK in host.marks():
            if time.monotonic() >= until:
                kube.say("the Run's session was not released within %d s: going on" % host.RELEASE_SECONDS)
                return
            sleep(0.1)

    def lower(self, power_off, sleep):
        """The driver stopped and the arms let sink, then, when ``power_off``, the motors off; each step waited for up
        to SHUT_DOWN_SECONDS. NotReached when one did not take (the vendor's service failing raises too). A step is left
        out only when the monitor reports that it is not needed."""
        def reach(check, seconds, late):
            if not self.wait(check, seconds, sleep):
                raise NotReached(504, late, self.monitor.state())

        if not self.wait(lambda s: not s["driver"], 0, sleep):
            self.send("driver_off")
            reach(lambda s: not s["driver"], SHUT_DOWN_SECONDS,
                  "the driver is not reported stopped %d s after driver_off" % SHUT_DOWN_SECONDS)
        reach(lambda s: s["driver_stop_wait_s"] == 0, SHUT_DOWN_SECONDS, "the driver's stop has not settled")
        if power_off and not self.wait(lambda s: not s["powered"], 0, sleep):
            self.send("power_off")
            reach(lambda s: not s["powered"], SHUT_DOWN_SECONDS,
                  "the motors are not reported off %d s after power_off" % SHUT_DOWN_SECONDS)

    def shut_down(self, sleep):
        """The driver stopped and the motors off (lower), once the session of the Run the robot is taken from is
        released."""
        self.release(sleep)
        self.lower(True, sleep)
        return dict(sent="shut_down", value=False, success=True, message="off", state=self.monitor.state())

    def bring_up(self, sleep):
        """Powered and the driver ready: power on unless powered (once the POWER_OFF_SECONDS since the motors went off
        are over), the driver once the motors are on, each step waited for up to BRING_UP_SECONDS; else NotReached."""
        self.wait(lambda s: s["power_wait_s"] == 0, POWER_OFF_SECONDS + 1.0, sleep)
        state = self.monitor.state()
        if not state["powered"]:
            refused = refusal("power_on", state)
            if refused:
                raise NotReached(409, refused, state)
            self.send("power_on")
            if not self.wait(lambda s: s["powered"], BRING_UP_SECONDS, sleep):
                raise NotReached(504, "not powered within %d s" % BRING_UP_SECONDS, self.monitor.state())
        if not self.monitor.state()["driver"]:
            self.send("driver_on")
        if not self.wait(lambda s: s["ready"] or s["errors"], BRING_UP_SECONDS, sleep):
            raise NotReached(504, "not ready within %d s" % BRING_UP_SECONDS, self.monitor.state())
        state = self.monitor.state()
        if state["errors"]:
            raise NotReached(504, "errors: %s" % ",".join(state["errors"]), state)
        return dict(sent="bring_up", value=True, success=True, message="ready", state=state)
