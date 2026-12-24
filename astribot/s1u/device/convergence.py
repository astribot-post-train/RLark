"""An S1U brought to its desired state (off | powered | ready) one step at a time, whenever its Node, its codes or its
driver's process change (node_link.follow): up always, each recovery recorded; down only when a person lowers it or a
maintenance's lease holds it. The whole description is astribot/docs/s1u-robot.md."""
import json
import time
from pathlib import Path

import host
from monitor import HEALTH_SECONDS, refusal

DESIRED = ("off", "powered", "ready")
CLOCK_FILE = Path("/host/clock.json")  # the clock container's last measurement (clock/clock.py)
# A clock about to lock: the driver waits for it (at most CLOCK_WAIT_SECONDS), since once it runs the clock only slews.
CLOCK_SETTLING = (None, "slewing", "unreachable", "no_hardware_clock")
CLOCK_WAIT_SECONDS = 30.0
RETRY_SECONDS, RETRY_LIMIT = dict(power_on=15.0, driver_on=10.0), 600.0  # the vendor takes 8 s and 3 s
STEADY_SECONDS = 20.0
DOWN_RETRY_SECONDS = 5.0  # a step down whose effect the codes do not show yet is asked for again after this
LOOK_SECONDS = 0.2  # between looks


def raising_step(state, target):
    """The button that brings the robot a step up towards ``target``, or None once it is there."""
    if target != "off" and not state["powered"]:
        return "power_on"
    return "driver_on" if target == "ready" and not state["driver"] else None


def lowering_step(state, target):
    """The button that brings the robot a step down towards ``target``, or None once it is no higher."""
    if target != "ready" and state["driver"]:
        return "driver_off"
    return "power_off" if target == "off" and state["powered"] else None


class StepUp:
    """The step up under way: ``action`` (None: none), when it may be sent again and how often it was."""

    def __init__(self, action=None):
        self.action, self.attempts = action, 0  # the repair pipeline takes over a driver that falls again and again
        self.retry_at, self.pause = 0.0, RETRY_SECONDS.get(action, 0.0)

    def sent(self, now):
        self.retry_at, self.pause, self.attempts = now + self.pause, min(self.pause * 2, RETRY_LIMIT), self.attempts + 1


class Convergence:
    """Where the convergence of ``power`` (power.Power) is; its lock is held during a step."""

    def __init__(self, power):
        self.power = power
        self.waiting, self.recovered = "", []  # why nothing converges now; the recoveries
        self.leased = False  # a maintenance's lease lowers the robot: it is taken from its Run meanwhile
        self.converged, self.steady_at = False, None  # as desired; since when it is up
        self.up = StepUp()
        self.down, self.down_again_at = None, 0.0  # the last step down, and when it may be sent again
        self.clock_wait_at = None  # since when driver_on waits for the clock

    def step(self, label, now, lease):
        """One step towards the desired state: that of ``label`` (the Node's label WANTED, "<state>" or
        "<state>.<when>"; anything else reads ready), or ready while the label is still the one a Run used the robot
        under; under a held ``lease`` (host.maintenance) the lower of it and the lease's. ``now`` is a monotonic time.
        At most one of the vendor's services is called; ``waiting`` says why none is."""
        self.waiting = self.not_converging()
        if self.waiting:
            return
        desired = self.read_label(label)
        state = self.power.monitor.state()
        if not state["monitor"]:
            self.waiting = "the vendor's system monitor does not answer"
            return
        held = bool(lease and lease.get("held"))
        lowered = held and DESIRED.index(lease["power"]) < DESIRED.index(desired)
        if lowered != self.leased:
            self.leased = lowered
            self.power.mirror()
        target = lease["power"] if lowered else desired
        down = lowering_step(state, target)
        # A held lease lowers the robot also when it was lowered to its desired state before and started at the
        # vendor's page since: left alone, it would keep the maintenance waiting for good.
        if down and (target != self.power.applied or held):
            self.waiting = self.step_down(down, state, target, now, lease)
            return
        if target != self.power.applied:
            # What it comes back up from was asked for: bringing it up again is no recovery.
            self.power.keep(desired, target)
            self.converged = False
        self.waiting = self.step_up(state, target, now, lease)

    def not_converging(self):
        """What else has the robot, so that the convergence leaves it alone, or ""."""
        restart, repairing = self.power.restart, self.power.repairing
        if restart.running():
            return "restart %s: %s" % (restart.now["id"], restart.now["phase"])
        return "repair: %s" % repairing if repairing else ""

    def read_label(self, label):
        """The desired state by ``label``, kept when it changed."""
        power = self.power
        if label != power.used:
            power.used = None  # set again at RLark since the Run: the label's state is in force
        desired = label.split(".")[0]
        if power.used is not None or desired not in DESIRED:
            desired = "ready"
        if desired != power.desired or label != power.label:
            power.label = label
            power.yielded = power.claim() if desired != "ready" else None
            # A press lowers the robot to its state even if it was lowered to it before: it may have been started at
            # the vendor's page since. applied "ready" stands for "not lowered since the press" (ready lowers nothing).
            power.keep(desired, power.applied if desired == "ready" else "ready")
            power.mirror()
            self.up, self.down, self.down_again_at = StepUp(), None, 0.0
        return desired

    def step_up(self, state, target, now, lease):
        """A step up towards ``target``: why none is sent, or ""."""
        if lease and lease["kind"]:
            return "maintenance: %s" % lease["why"]
        action = raising_step(state, target)
        if action is None:
            self.stay_up(now)
            return ""
        self.steady_at = None
        refused = self.up_refusal(action, state, now, lease)
        if refused:
            return refused
        if action != self.up.action:  # the step before took: this one is a first attempt
            self.up = StepUp(action)
        if now < self.up.retry_at:
            # A driver that falls at once falls on the hardware's codes (a motor's undervoltage), only for a moment.
            last_errors = self.power.monitor.last_errors
            fell_on = "; last error codes %s" % ",".join(last_errors) if last_errors else ""
            return "%s asked for; again %d s after it if it does not take%s" % (action, self.up.pause / 2, fell_on)
        was = self.power.monitor.summary()
        print("%s %s: the desired state is %s and the robot is %s" % (time.strftime("%F %T"), action, target, was), flush=True)
        if self.converged:  # it was as desired and fell from it: a recovery, for people to read
            self.recovered = (self.recovered + [dict(at=time.time(), action=action, was=was)])[-5:]
        self.power.send(action)
        self.up.sent(now)
        return ""

    def stay_up(self, now):
        """The robot is as desired: once it was for STEADY_SECONDS, the next step up is a first one again."""
        self.converged, self.clock_wait_at = True, None
        self.steady_at = now if self.steady_at is None else self.steady_at
        if now - self.steady_at >= STEADY_SECONDS:
            self.up, self.power.monitor.past_limit = StepUp(), []

    def step_down(self, action, state, target, now, lease):
        """Lowered by a person or for a maintenance, whatever marks the robot in use, once the device layer has
        released the Run's session (its claim withheld): the driver, then the motors."""
        if host.DEVICE_MARK in host.marks():
            return "%s waits for the device layer to release the Run's session" % action
        if action == "power_off" and state["driver_stop_wait_s"] > 0:
            return "power_off waits: the arms sink for %.0f s after the driver's stop" % self.power.monitor.driver_stop_seconds
        if action == self.down and now < self.down_again_at:
            return "%s: asked for" % action
        why = "maintenance: %s" % lease["why"] if self.leased else "the desired state is %s" % target
        print("%s %s: %s" % (time.strftime("%F %T"), action, why), flush=True)
        self.power.send(action)
        self.up, self.down, self.down_again_at = StepUp(), action, now + DOWN_RETRY_SECONDS
        return ""

    def up_refusal(self, action, state, now, lease):
        """Why the step ``action`` up is not sent now, or ""."""
        if lease is None:
            return "the node tuner has not said yet whether this boot needs a maintenance"
        if state["emergency_stop"]:
            return "emergency stop"
        if state["errors"]:
            return "errors %s" % ",".join(state["errors"])
        if refusal(action, state):
            return "the motors are not ready for %s yet" % action
        if action == "driver_on":
            return self.driver_on_refusal(now)
        return "" if self.power.hardware_serves() else "power_on: the vendor's hardware service is not there yet"

    def driver_on_refusal(self, now):
        """Why the driver is not started on motors that are ready, or ""; one that hangs is stopped first."""
        monitor, repair_refusal = self.power.monitor, self.power.repair.driver_refusal()
        if repair_refusal:
            return repair_refusal
        if monitor.process is not None:
            self.stop_hung_driver(monitor.process, now)
            return "driver_off: the driver's process hangs"
        if monitor.hardware_at is not None and monitor.hardware_at < monitor.gone_at + HEALTH_SECONDS:
            return "driver_on: the hardware has not reported since the driver's end"
        # The clock is jumped only while the driver is stopped: within a millisecond of the site's before the
        # driver starts (after a power cut above all), whoever holds the robot, rather than slewing under it.
        clocked = json.loads(CLOCK_FILE.read_text()).get("state") if CLOCK_FILE.exists() else None
        self.clock_wait_at = now if self.clock_wait_at is None else self.clock_wait_at
        if clocked in CLOCK_SETTLING and now - self.clock_wait_at < CLOCK_WAIT_SECONDS:
            return "driver_on waits for the clock to lock to the site's (%s)" % (clocked or "not measured")
        return ""

    def stop_hung_driver(self, process, now):
        """The driver says nothing any more and its process lives on: the vendor starts no second one."""
        if self.down == "driver_off" and now < self.down_again_at:
            return
        print("%s driver_off: the driver's process %d hangs" % (time.strftime("%F %T"), process), flush=True)
        self.down, self.down_again_at = "driver_off", now + DOWN_RETRY_SECONDS
        self.power.send("driver_off")
