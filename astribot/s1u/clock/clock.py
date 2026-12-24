"""The robot's clock held to the site's time, a container of the Addon s1u-robot; the whole description is
astribot/docs/s1u-robot.md. Standard library only (/usr/bin/python3); privileged for the hardware clock's device, in
the host's PID namespace.

The vendor's time chain (ptp4l, phc2sys) is left as it is; this trims its root, the NIC's hardware clock phc2sys
reads: every PERIOD_SECONDS it measures the system clock against the site's time source by SNTP
(S1U_SITE_TIME_SOURCE) and sets that clock's frequency (a PI servo within LIMIT_PPM, its learned rate kept in SERVO).
A clock more than LOCKED_SECONDS off is jumped, only while the vendor's driver is stopped; an exchange longer than
ROUND_TRIP_SECONDS steers only by what is proven beyond half its round trip. While more than one phc2sys writes the
system clock it is contested: nothing is measured, and the surplus copies are ended once a boot (time_chain.py). It
also answers NTP on the robot's own network for the Orin (ntp.py).

The state is on the Node: label rlark.io/clock-state (locked | slewing | imprecise | contested | no_source |
unreachable | no_hardware_clock), annotation rlark.io/clock-report, and in /run/rlark/s1u/clock.json on the host.
"""
import ctypes
import json
import os
import signal
import sys
import threading
import time

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))  # kube.py, beside this directory
import kube  # noqa: E402
import ntp  # noqa: E402
import time_chain  # noqa: E402

STATE, REPORT = "rlark.io/clock-state", "rlark.io/clock-report"
PERIOD_SECONDS, RETRY_SECONDS = 16, 2  # a site that answers again is measured within seconds
LIMIT_PPM = 500.0
LOCKED_SECONDS = 0.001  # within 1 ms of the site, counting half the round trip as unknown
ROUND_TRIP_SECONDS = 0.01  # a longer exchange queued on a busy link: its offset is off by up to half of it
# The vendor's phc2sys moves the system clock after a jump of the hardware clock only over seconds: until then a
# measurement still reads the old offset, and jumping by it again would double the error each time.
SETTLE_SECONDS = 60
SERVO = "/state/clock-servo.json"  # the oscillator's learned rate, kept across restarts and power cuts
VENDOR = "/in-use/vendor"  # the mark of a robot its vendor holds (the host's /run/rlark/in-use)
ADJ_FREQUENCY, ADJ_SETOFFSET, ADJ_NANO = 0x0002, 0x0100, 0x2000


class Timex(ctypes.Structure):
    """struct timex of clock_adjtime(2)."""
    _fields_ = [("modes", ctypes.c_uint), ("offset", ctypes.c_long), ("freq", ctypes.c_long),
                ("maxerror", ctypes.c_long), ("esterror", ctypes.c_long), ("status", ctypes.c_int),
                ("constant", ctypes.c_long), ("precision", ctypes.c_long), ("tolerance", ctypes.c_long),
                ("seconds", ctypes.c_long), ("fraction", ctypes.c_long), ("tick", ctypes.c_long),
                ("ppsfreq", ctypes.c_long), ("jitter", ctypes.c_long), ("shift", ctypes.c_int),
                ("stabil", ctypes.c_long), ("jitcnt", ctypes.c_long), ("calcnt", ctypes.c_long),
                ("errcnt", ctypes.c_long), ("stbcnt", ctypes.c_long), ("tai", ctypes.c_int),
                ("padding", ctypes.c_int * 11)]


class Servo:
    """A PI servo on the offset (seconds ahead): the hardware clock's frequency in ppm, within LIMIT_PPM. The gains
    are low and critically damped (0.05 and 0.05 ** 2 / 4 per period): the offset is SNTP's through the site's tunnel,
    a millisecond or two of noise, and this clock is the grandmaster of the robot's PTP. With linuxptp's gains that
    noise moved its rate by 100 ppm from one period to the next, and the vendor's monitor reported 12260000."""

    def __init__(self, period=PERIOD_SECONDS, total=0.0):
        self.proportional, self.integral, self.sum = 0.05 / period, 0.05 ** 2 / 4 / period, total

    def held(self):
        """The rate learned so far, without the offset's term: what the clock keeps while it cannot be measured."""
        return max(-LIMIT_PPM, min(LIMIT_PPM, -self.integral * self.sum * 1e6))

    def frequency(self, offset):
        ppm = -(self.proportional * offset + self.integral * self.sum) * 1e6
        if abs(ppm) < LIMIT_PPM:  # no wind-up while the rate is at its limit
            self.sum += offset
            ppm = -(self.proportional * offset + self.integral * self.sum) * 1e6
        return max(-LIMIT_PPM, min(LIMIT_PPM, ppm))


def idle(driver):
    """Whether the clock may be jumped or repaired now: the vendor's driver does not run and its vendor does not hold
    the robot."""
    return (not any(command and os.path.basename(command[0]) == driver for _, command in time_chain.processes())
            and not os.path.exists(VENDOR))


def adjust(device, ppm=None, step=None):
    """Sets the hardware clock's frequency (``ppm``) or moves it by ``step`` seconds."""
    libc = ctypes.CDLL("libc.so.6", use_errno=True)
    descriptor = os.open(device, os.O_RDWR)
    try:
        timex = Timex()
        if step is None:
            timex.modes, timex.freq = ADJ_FREQUENCY, int(ppm * 65536)
        else:
            whole = int(step // 1)
            timex.modes, timex.seconds, timex.fraction = ADJ_SETOFFSET | ADJ_NANO, whole, int((step - whole) * 1e9)
        # A file descriptor's dynamic clock: ((~fd) << 3) | 3.
        if libc.clock_adjtime(ctypes.c_int((~descriptor << 3) | 3), ctypes.byref(timex)) < 0:
            raise OSError(ctypes.get_errno(), "clock_adjtime on %s" % device)
    finally:
        os.close(descriptor)


def untrim():
    """The hardware clock back at its own rate, where it was trimmed: nothing follows it any more."""
    if os.path.exists("/host/clock.json"):
        device = json.load(open("/host/clock.json"))["device"]
        adjust(device, ppm=0.0)
        os.remove("/host/clock.json")


def publish(label, report=None):
    kube.patch_node(dict(labels={STATE: label}, annotations={} if report is None else {REPORT: json.dumps(report)}))


class Keeper:
    """The robot's clock held to ``source`` through the hardware clock's ``servo``; jumped only while the vendor's
    ``driver`` does not run."""

    def __init__(self, source, driver, servo):
        self.source, self.driver, self.servo = source, driver, servo
        self.label = None  # the state as last written to the Node
        self.stepped = -float("inf")  # when the hardware clock was last jumped

    def report(self, device, ppm, **fields):
        return dict(fields, frequency_ppm=ppm, source=self.source, device=device, at=time.time())

    def look(self):
        """One pass: (state, wait, report)."""
        chain = time_chain.copies()
        device = time_chain.hardware_clock([command for _, command in time_chain.processes()])
        if device and len(time_chain.writers(chain)) > 1:
            return "contested", PERIOD_SECONDS, self.contested(chain, device)
        if not self.source:
            return "no_source", PERIOD_SECONDS, None
        if device is None:  # the vendor's phc2sys is not up (yet)
            return "no_hardware_clock", PERIOD_SECONDS, None
        try:
            offset, round_trip = ntp.measure(self.source)
        except OSError:
            adjust(device, ppm=self.servo.held())  # holdover: a restarted container's clock keeps the learned rate
            return "unreachable", RETRY_SECONDS, None
        state, ppm = self.steer(device, offset, round_trip)
        adjust(device, ppm=ppm)
        return state, PERIOD_SECONDS, self.report(device, round(ppm, 2), offset_ms=round(offset * 1e3, 3),
                                                  round_trip_ms=round(round_trip * 1e3, 3))

    def contested(self, chain, device):
        """More than one phc2sys writes the system clock: the trim zeroed, the surplus copies ended once a boot when idle."""
        adjust(device, ppm=0.0)
        repaired = os.path.exists(time_chain.REPAIRED)
        ending = [] if repaired else time_chain.surplus(chain, time_chain.monitored())
        if ending and idle(self.driver):
            time_chain.repair(ending)
            ending = []
        elif repaired and self.label != "contested":
            print("Clock: contested again after this boot's repair: left to the vendor", flush=True)
        return self.report(device, 0.0, contested=len(time_chain.writers(chain)), surplus=len(ending))

    def steer(self, device, offset, round_trip):
        """(state, the frequency to set in ppm) for one measurement; a clock too far off is jumped while idle."""
        if round_trip > ROUND_TRIP_SECONDS:
            # Queued on a busy link the exchange proves only the part of the offset beyond half its round trip:
            # the servo is steered by that alone (none while within it), and nothing is jumped.
            proven = max(0.0, abs(offset) - round_trip / 2)
            return "imprecise", self.servo.frequency(proven if offset > 0 else -proven)
        if abs(offset) - round_trip / 2 > LOCKED_SECONDS and idle(self.driver):
            if time.monotonic() - self.stepped >= SETTLE_SECONDS:
                adjust(device, step=-offset)
                self.stepped = time.monotonic()
                print("Stepped %s by %+.4f s (its driver stopped)" % (device, -offset), flush=True)
            return "slewing", self.servo.held()
        ppm = self.servo.frequency(offset)
        kube.replace(SERVO, json.dumps(dict(sum=self.servo.sum, at=time.time())))
        return "locked" if abs(offset) + round_trip / 2 <= LOCKED_SECONDS else "slewing", ppm

    def keep(self):
        """One pass after another, for ever; the state on the host at each, on the Node at every change and once a
        minute."""
        published = 0.0
        while True:
            state, wait, report = self.look()
            if report:
                report["state"] = state
                kube.replace("/host/clock.json", json.dumps(report))  # for the power service and the node tuner
            if state != self.label:  # one line per change
                print("Clock: %s %s" % (state, report or ""), flush=True)
            if state != self.label or (report and time.time() - published > 60):
                try:
                    publish(state, report)
                    self.label, published = state, time.time()
                except OSError:
                    pass  # the API server is away: again at the next pass
            time.sleep(wait)


def learned_servo():
    try:
        return Servo(total=json.load(open(SERVO))["sum"])
    except OSError:  # never trimmed on this machine
        return Servo()


def main():
    profile = kube.profile(os.environ["S1U_NODE_PROFILE"])
    # Off the SDK core and the device layer's CPUs, which kubelet's pool for Pods holds too.
    os.sched_setaffinity(0, kube.cpus(profile["S1U_KUBERNETES_CPUS"]))
    source = os.environ.get("S1U_SITE_TIME_SOURCE", "")
    print("Clock of %s against %s" % (os.environ["NODE_NAME"], source or "no site time source"), flush=True)
    if os.environ["S1U_NODE_WANTED"] == "removed":
        untrim()
        publish("removed")
        while True:
            time.sleep(3600)
    threading.Thread(target=ntp.serve, args=(profile["S1U_ROS_IP_ADDRESS"],), daemon=True).start()
    # A robot returned to its vendor has no servo: a trim left behind would carry its clock off for good.
    signal.signal(signal.SIGTERM, lambda *_: (untrim(), os._exit(0)))
    Keeper(source, profile["S1U_VENDOR_DRIVER"], learned_servo()).keep()


if __name__ == "__main__":
    main()
