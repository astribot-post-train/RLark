"""The robot's clock held to the site's time (user 11-13): a container of the node tuner's Pod (Addon
s1u-robot), on every S1U robot x86.

The vendor has its own time chain, started by its boot scripts and left as it is (but for copies of it, below): ptp4l makes the x86 the PTP
master of the robot's internal network, phc2sys makes the x86's system clock follow that NIC's hardware clock, and
the Orin follows over PTP. The chain's root is the NIC's oscillator, which nothing ties to real time: measured 11-12,
s1u_01 was 1.0 s and s1u_02 0.3 s behind the site. (chrony on the x86 would be a second servo on the system clock
phc2sys already steers.)

This trims the root: every PERIOD_SECONDS it measures the system clock against the site's time source by SNTP
(S1U_SITE_TIME_SOURCE, the Addon's parameter timeSource: the site's, not the robot model's; the best
of a few exchanges) and sets the frequency of the hardware clock phc2sys reads (a
PI servo, within LIMIT_PPM). The vendor's chain carries the correction to the system clock and to the Orin. It only
changes the rate: 1 s is made up in about 35 minutes. The rate it has learned is kept on the host's disk (SERVO), so a
container restarted or a robot whose power was cut comes back at its oscillator's rate rather than hundreds of ppm off,
and keeps that rate while the site does not answer (retried every RETRY_SECONDS) or answers only over a queued link
(an exchange longer than ROUND_TRIP_SECONDS is reported as imprecise and steers only by the part of the offset beyond
half its round trip: a good clock is not pulled after a queue, a clock truly off is still brought back). Stopped (the robot returned to
its vendor among them), it leaves the hardware clock at its own rate. A jump is made only while the clock is more than
LOCKED_SECONDS off (past half the round trip), the vendor's driver is not running, and no Run holds the robot nor any component uses it (the claim file and the marks
under /run/rlark/in-use, as the power service reads them): a Run's timestamps never jump. After a power cut none of
those is left (they are in /run), so the first measurement jumps the clock to within a millisecond, and the power
service waits for that before it starts the driver. For a robot that sits
unclaimed and idle with its driver running, the node tuner stops the driver for the jump (its maintenance "clock",
tuner/node_tuner.py). The site's time source is a hub's tunnel address, where its station-gateway serves the hub's
clock (astribot/station-gateway/sntp.go), usually by a name the site's network declares: the station-gateway keeps it
in the machine's /etc/hosts, which this container mounts as its own, so every measurement resolves it anew. Without a time source in the profile, or while none answers, it changes
nothing.

While more than one phc2sys sets the system clock (the vendor's start script has no lock, so two starts of it leave
two), it saws by tens of ms and any measurement of it is an alias: the state is contested, nothing is measured or
stepped, and the hardware clock runs at its own rate. Where a jump would be allowed (below: the robot idle, its driver
stopped), the surplus copies get SIGTERM (repair): of the phc2sys that write the system clock from one NIC, and of
that NIC's ptp4l, all but one each; nothing else of the vendor's is touched, and no more than once a
boot (a vendor that starts two again would have its arms lowered again and again). Both that stay are of one run of the script: the one whose output the vendor's ptp_monitor holds open,
else the newest. The next pass measures again.

The state is on the Node: label rlark.io/clock-state (locked: |offset| + round trip / 2 within LOCKED_SECONDS |
slewing | imprecise | contested | no_source | unreachable | no_hardware_clock) and annotation rlark.io/clock-report
(offset_ms, round_trip_ms, frequency_ppm, source, device, at; contested has
contested, how many phc2sys there are, and surplus, how many copies a repair would end now, in place of offset_ms),
and in
/run/rlark/s1u/clock.json on the host, which node_profile.sh status notes.

Standard library only (/usr/bin/python3); privileged for the hardware clock's device, in the host's PID namespace."""
import ctypes
import glob
import json
import os
import signal
import socket
import ssl
import struct
import threading
import time
import urllib.request

ACCOUNT = "/var/run/secrets/kubernetes.io/serviceaccount"
STATE, REPORT = "rlark.io/clock-state", "rlark.io/clock-report"
PERIOD_SECONDS, RETRY_SECONDS = 16, 2  # a site that answers again is measured within seconds
LIMIT_PPM = 500.0
LOCKED_SECONDS = 0.001  # within 1 ms of the site, counting half the round trip as unknown
ROUND_TRIP_SECONDS = 0.01  # a longer exchange queued on a busy link: its offset is off by up to half of it
EXCHANGE_SECONDS = 2.0  # a link queued for most of a second still answers
# The vendor's phc2sys moves the system clock after a jump of the hardware clock only over seconds: until then a
# measurement still reads the old offset, and jumping by it again would double the error each time.
SETTLE_SECONDS = 60
SERVO = "/state/clock-servo.json"  # the oscillator's learned rate, kept across restarts and power cuts
ENDED_SECONDS = 10  # a copy ends within this of its SIGTERM
REPAIRED = "/host/clock-repair.json"  # this boot's repair (the host's /run: gone with the boot)
PROC = "/proc"
NTP_EPOCH = 2208988800  # seconds from 1900 to 1970
CLAIM, IN_USE = "/host/claim", "/in-use"  # the Run that holds the robot; each component's mark of its use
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


def api_server():
    """host:port of the API server as this robot's kubelet reaches it (the node tuner writes it): the cluster's
    service address answers only once kube-proxy runs again after kubelet started (a takeover), this one at once."""
    try:
        return open("/host/api-server").read().strip()
    except OSError:
        return "%s:%s" % (os.environ["KUBERNETES_SERVICE_HOST"], os.environ["KUBERNETES_SERVICE_PORT"])


def offset_of(reply, sent, received):
    """(seconds this clock is ahead of the server, round trip) from an NTP reply and this clock's send and receive
    times."""
    fields = struct.unpack("!12I", reply[:48])
    server_received = fields[8] - NTP_EPOCH + fields[9] / 2 ** 32
    server_sent = fields[10] - NTP_EPOCH + fields[11] / 2 ** 32
    return ((sent - server_received) + (received - server_sent)) / 2, (received - sent) - (server_sent - server_received)


def measure(source, exchanges=4):
    """(offset, round trip) of this system clock to ``source`` (seconds ahead), from the exchange with the shortest
    round trip. A lost exchange is skipped; OSError when none was answered. A reply is matched to its request by the
    transmit time echoed back, so a late one is never taken for the next."""
    samples = []
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as connection:
        connection.settimeout(EXCHANGE_SECONDS)
        for _ in range(exchanges):
            sent = time.time()
            stamp = struct.pack("!2I", int(sent) + NTP_EPOCH, int(sent % 1 * 2 ** 32))
            connection.sendto(b"\x23" + bytes(39) + stamp, (source, 123))  # version 4, client
            try:
                while (reply := connection.recv(64))[24:32] != stamp:
                    pass
            except socket.timeout:
                continue
            samples.append(offset_of(reply, sent, time.time()))
    if not samples:
        raise OSError("%s answered none of %d exchanges" % (source, exchanges))
    return min(samples, key=lambda sample: sample[1])


class Servo:
    """A PI servo on the offset (seconds ahead): the hardware clock's frequency in ppm, within LIMIT_PPM. The gains
    are low and critically damped (0.05 and 0.05 ** 2 / 4 per period): the offset is SNTP's through the site's tunnel,
    a millisecond or two of noise, and this clock is the grandmaster of the robot's PTP. With linuxptp's gains (0.7,
    0.3) that noise moved its rate by 100 ppm and more from one period to the next (12-03: -162, -57, -12, +14 ppm
    in eight minutes on a locked robot), while every robot's vendor monitor said PC 时间同步失败 (12260000) every
    two minutes."""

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


def processes():
    """Each process of the host as (pid, argument list): this Pod is in the host's PID namespace."""
    for path in glob.glob(PROC + "/[0-9]*/cmdline"):
        try:
            yield int(path.split("/")[-2]), open(path).read().split("\0")[:-1]
        except OSError:  # it ended meanwhile
            pass


def idle(driver):
    """Whether the clock may be jumped or repaired now: the vendor's driver does not run, no Run holds the robot and no
    component uses it (a robot its vendor holds is in use, by the mark "vendor")."""
    return (not any(command and os.path.basename(command[0]) == driver for _, command in processes())
            and not os.path.exists(CLAIM) and not os.listdir(IN_USE))


def copy_of(pid):
    """What a process is: its arguments, start (clock ticks since boot), parent and standard output. OSError once it
    has ended."""
    stat = open("%s/%d/stat" % (PROC, pid)).read().rsplit(")", 1)[1].split()
    return dict(pid=pid, command=open("%s/%d/cmdline" % (PROC, pid)).read().split("\0")[:-1], start=int(stat[19]),
                parent=int(stat[1]), stdout=os.readlink("%s/%d/fd/1" % (PROC, pid)))


def option(command, name):
    return [value for key, value in zip(command, command[1:]) if key == name]


def copies():
    """The vendor's time chain on this host: every phc2sys that writes the system clock and every ptp4l, as copy_of
    reads them. argv[0] tells them from the sudo that started each, whose arguments are the same."""
    found = []
    for pid, command in processes():
        name = os.path.basename(command[0]) if command else ""
        if name == "ptp4l" or name == "phc2sys" and option(command, "-c") == ["CLOCK_REALTIME"]:
            try:
                found.append(copy_of(pid))
            except OSError:  # it ended meanwhile
                pass
    return found


def writers(chain):
    return [copy for copy in chain if os.path.basename(copy["command"][0]) == "phc2sys"]


def monitored():
    """The pipes and files the vendor's ptp_monitor, which judges the chain by its output, holds open."""
    held = set()
    for pid, command in processes():
        if command and os.path.basename(command[0]).startswith("python") and any(
                os.path.basename(argument) == "ptp_monitor.py" for argument in command):
            for path in glob.glob("%s/%d/fd/*" % (PROC, pid)):
                try:
                    held.add(os.readlink(path))
                except OSError:  # closed meanwhile
                    pass
    return {target for target in held if target.startswith(("pipe:", "/")) and not target.startswith("/dev/")}


def surplus(chain, held):
    """The copies of ``chain`` to end: of the phc2sys that follow one NIC's clock, where there are several, and of that
    NIC's ptp4l, all but one each. The one that stays writes to what is in ``held`` (monitored), if that is so of exactly
    one of each, so that the two belong together; else the newest of each."""
    doubled = []
    for interface in {tuple(option(copy["command"], "-s")) for copy in writers(chain)}:
        following = [copy for copy in writers(chain) if tuple(option(copy["command"], "-s")) == interface]
        serving = [copy for copy in chain if os.path.basename(copy["command"][0]) == "ptp4l"
                   and tuple(option(copy["command"], "-i")) == interface]
        if len(following) > 1:
            doubled += [group for group in (following, serving) if len(group) > 1]
    read = [[copy for copy in group if copy["stdout"] in held] for group in doubled]
    if not all(len(group) == 1 for group in read):
        read = [[max(group, key=lambda copy: copy["start"])] for group in doubled]
    return [copy for group, (kept,) in zip(doubled, read) for copy in group if copy is not kept]


def repair(ending):
    """SIGTERM to each copy of ``ending`` that is still the process it was, and what became of the chain."""
    with open(REPAIRED, "w") as target:
        json.dump(dict(at=time.time(), ended=ending), target)
    for copy in copies():
        print("Time chain before: %s%s" % ("ending " if copy in ending else "", copy), flush=True)
    for copy in ending:
        try:
            if copy_of(copy["pid"]) == copy:
                os.kill(copy["pid"], signal.SIGTERM)
                continue
        except OSError:  # it ended by itself
            pass
        print("Pid %d is not that process any more: not signalled" % copy["pid"], flush=True)
    until = time.monotonic() + ENDED_SECONDS
    while any(copy in ending for copy in copies()) and time.monotonic() < until:
        time.sleep(0.5)
    for copy in copies():
        print("Time chain after: %s%s" % ("still there " if copy in ending else "", copy), flush=True)


def hardware_clock(commands):
    """The device of the hardware clock the vendor's phc2sys makes the system clock follow, or None while it does
    not run: its -s interface's PTP clock."""
    for command in commands:
        if command and os.path.basename(command[0]) == "phc2sys" and "-s" in command:
            devices = glob.glob("/sys/class/net/%s/device/ptp/ptp*" % command[command.index("-s") + 1])
            return "/dev/" + os.path.basename(devices[0]) if devices else None
    return None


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


def publish(node, label, report=None):
    annotations = {} if report is None else {REPORT: json.dumps(report)}
    request = urllib.request.Request(
        "https://%s/api/v1/nodes/%s" % (api_server(), node),
        data=json.dumps({"metadata": {"labels": {STATE: label}, "annotations": annotations}}).encode(),
        method="PATCH", headers={"Authorization": "Bearer " + open(ACCOUNT + "/token").read(),
                                 "Content-Type": "application/merge-patch+json"})
    urllib.request.urlopen(request, context=ssl.create_default_context(cafile=ACCOUNT + "/ca.crt"), timeout=10)


def answer(request, received, now):
    """An NTP server's reply (version of the request, server mode, stratum 3) to ``request``, received at ``received``
    and sent at ``now`` (this clock's seconds)."""
    def stamp(seconds):
        seconds += NTP_EPOCH
        return int(seconds), int(seconds % 1 * 2 ** 32)
    version = request[0] >> 3 & 7
    return struct.pack("!BBbb3I", version << 3 | 4, 3, 6, -20, 0, 0, 0x52 << 24 | 0x4C << 16 | 0x4B << 8) + struct.pack(
        "!2I", *stamp(now)) + request[40:48] + struct.pack("!4I", *stamp(received), *stamp(now))


def serve(address):
    """NTP for the robot's own network (its Orin, whose start script sets its clock by NTP before its time chain
    starts: S1U_ORIN_NTP_NAMES), from this host's clock, which this container holds to the site's."""
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as server:
        server.bind((address, 123))
        while True:
            request, client = server.recvfrom(512)
            received = time.time()
            if len(request) >= 48:
                server.sendto(answer(request, received, time.time()), client)


def main():
    lines = (line.split("=", 1) for line in open(os.environ["S1U_NODE_PROFILE"]).read().splitlines()
             if "=" in line and line[0] != "#")
    profile = {key: value.strip('"') for key, value in lines}
    # Off the SDK core and the device layer's CPUs, which kubelet's pool for Pods holds too (device_pod.yaml).
    os.sched_setaffinity(0, {cpu for part in profile["S1U_KUBERNETES_CPUS"].split(",")
                             for cpu in range(int(part.split("-")[0]), int(part.split("-")[-1]) + 1)})
    source, driver, node = os.environ.get("S1U_SITE_TIME_SOURCE", ""), profile["S1U_VENDOR_DRIVER"], os.environ["NODE_NAME"]
    try:
        servo = Servo(total=json.load(open(SERVO))["sum"])
    except OSError:  # never trimmed on this machine
        servo = Servo()
    label, published, stepped = None, 0.0, -float("inf")
    print("Clock of %s against %s" % (node, source or "no site time source"), flush=True)
    if os.environ["S1U_NODE_WANTED"] == "removed":
        untrim()
        publish(node, "removed")
        while True:
            time.sleep(3600)
    threading.Thread(target=serve, args=(profile["S1U_ROS_IP_ADDRESS"],), daemon=True).start()
    # A robot returned to its vendor has no servo: a trim left behind would carry its clock off for good.
    signal.signal(signal.SIGTERM, lambda *_: (untrim(), os._exit(0)))
    while True:
        report, wait = None, PERIOD_SECONDS
        chain = copies()
        device = hardware_clock([command for _, command in processes()])
        if device and len(writers(chain)) > 1:
            now = "contested"
            adjust(device, ppm=0.0)
            repaired = os.path.exists(REPAIRED)
            ending = [] if repaired else surplus(chain, monitored())
            if ending and idle(driver):
                repair(ending)
                ending = []
            elif repaired and label != "contested":
                print("Clock: contested again after this boot's repair: left to the vendor", flush=True)
            report = dict(contested=len(writers(chain)), surplus=len(ending), frequency_ppm=0.0, source=source,
                          device=device, at=time.time())
        elif not source:
            now = "no_source"
        elif device is None:
            now = "no_hardware_clock"  # the vendor's phc2sys is not up (yet)
        else:
            try:
                offset, round_trip = measure(source)
            except OSError:
                now, wait = "unreachable", RETRY_SECONDS
                adjust(device, ppm=servo.held())  # holdover: a restarted container's clock keeps the learned rate
            else:
                # Queued on a busy link the exchange proves only the part of the offset beyond half its round trip:
                # the servo is steered by that alone (none while within it), and nothing is jumped.
                if round_trip > ROUND_TRIP_SECONDS:
                    proven = max(0.0, abs(offset) - round_trip / 2)
                    now, ppm = "imprecise", servo.frequency(proven if offset > 0 else -proven)
                elif abs(offset) - round_trip / 2 > LOCKED_SECONDS and idle(driver):
                    if time.monotonic() - stepped >= SETTLE_SECONDS:
                        adjust(device, step=-offset)
                        stepped = time.monotonic()
                    now, ppm = "slewing", servo.held()
                    print("Stepped %s by %+.4f s (the robot is idle, its driver stopped)" % (device, -offset), flush=True)
                else:
                    ppm = servo.frequency(offset)
                    now = "locked" if abs(offset) + round_trip / 2 <= LOCKED_SECONDS else "slewing"
                    with open(SERVO + ".new", "w") as target:
                        json.dump(dict(sum=servo.sum, at=time.time()), target)
                    os.replace(SERVO + ".new", SERVO)
                adjust(device, ppm=ppm)
                report = dict(offset_ms=round(offset * 1e3, 3), round_trip_ms=round(round_trip * 1e3, 3),
                              frequency_ppm=round(ppm, 2), source=source, device=device, at=time.time())
        if report:
            report["state"] = now  # for the power service, which waits for a lock before it starts the driver
            with open("/host/clock.json.new", "w") as target:
                json.dump(report, target)
            os.replace("/host/clock.json.new", "/host/clock.json")
        if now != label or (report and time.time() - published > 60):
            if now != label:  # one line per change
                print("Clock: %s %s" % (now, report or ""), flush=True)
            try:
                publish(node, now, report)
                label, published = now, time.time()
            except OSError:
                pass  # the API server is away: again at the next pass
        time.sleep(wait)


if __name__ == "__main__":
    main()
