"""The S1U as the power service's parts share it (power.py puts them together): its Node as last watched, its desired
state, its monitor, the vendor's buttons, and the claim of the Run that holds it, withheld while RLark takes the
robot."""
import json
import threading
import time
from dataclasses import dataclass, field

import host
import kube
from desired_state import DesiredState
from monitor import POWER_OFF_SECONDS, Monitor, NotReached, refusal

SERVICES = {"power_on": ("power_command", True), "power_off": ("power_command", False),
            "driver_on": ("driver_command", True), "driver_off": ("driver_command", False),
            "restart": ("reboot_command", True)}
LOWERS = {"driver_off": "powered", "power_off": "off", "shut_down": "off", "restart": "off"}
BRING_UP_SECONDS = 60.0
SHUT_DOWN_SECONDS = 30.0
CLAIM = "rlark.io/robot-claim"
# What takes the robot from its Run: a maintenance's lease that lowers it, a person's home movement, a repair's step.
LEASE, HOME, REPAIR = "lease", "home", "repair"


@dataclass
class Node:
    """The robot's Node as last watched (node_link.watch); ``read``: whether it ever was."""
    read: bool = False
    labels: dict = field(default_factory=dict)
    annotations: dict = field(default_factory=dict)
    metadata: dict = field(default_factory=dict)  # whole, for an operator's commands; {} once the Node is deleted


class Robot:
    """``call(service, value)`` answers (success, message) for the vendor's three services; ``record`` keeps the desired
    state on the host."""

    def __init__(self, call, record, driver_stop_seconds):
        self.call = call
        self.changed = threading.Event()  # something the convergence goes by changed (node_link.follow)
        self.lock = threading.Lock()  # one button at a time
        self.mirroring = threading.Lock()  # the claim file is written from the watch, the convergence and the pose
        self.node = Node()
        self.desired, self.monitor = DesiredState(record), Monitor(driver_stop_seconds, self.changed)
        self.takers = {}  # what takes the robot from its Run now (take): {LEASE | HOME | REPAIR: its step}
        self.before_lowering = None  # called with each button that lowers the robot (power.py: Pose.give_way)

    def claim(self):
        """The Run that holds the robot by its Node as last watched, or None."""
        return self.node.labels.get(CLAIM)

    def taken(self, holder):
        """Whether RLark takes the robot from the Run ``holder`` now: for one of ``takers``, or by a lowering made while
        it held the robot."""
        return bool(holder) and (holder == self.desired.yielded or bool(self.takers))

    @property
    def repairing(self):
        """The repair pipeline's step under way, "" for none: nothing else acts then."""
        return self.takers.get(REPAIR, "")

    def take(self, taker, step=""):
        self.takers[taker] = step
        self.mirror()

    def give_back(self, taker):
        del self.takers[taker]
        self.mirror()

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
            self.before_lowering(action)
        success, message = self.call(name, value)
        if action == "power_off":
            self.monitor.powered_off_at = time.monotonic()
        return dict(sent=name, value=value, success=success, message=message)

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
