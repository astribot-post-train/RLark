"""The vendor's time chain on this host (ptp4l, phc2sys), as the robot's clock (clock.py) finds it among the host's
processes: which hardware clock the system clock follows, and the surplus copies ended where more than one phc2sys
writes it. Standard library only."""
import glob
import json
import os
import signal
import time

ENDED_SECONDS = 10  # a copy ends within this of its SIGTERM
REPAIRED = "/host/clock-repair.json"  # this boot's repair (the host's /run: gone with the boot)
PROC = "/proc"


def processes():
    """Each process of the host as (pid, argument list): this Pod is in the host's PID namespace."""
    for path in glob.glob(PROC + "/[0-9]*/cmdline"):
        try:
            yield int(path.split("/")[-2]), open(path).read().split("\0")[:-1]
        except OSError:  # it ended meanwhile
            pass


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


def servers(chain):
    return [copy for copy in chain if os.path.basename(copy["command"][0]) == "ptp4l"]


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


def on_interface(group, name, interface):
    """The copies of ``group`` whose option ``name`` is ``interface``."""
    return [copy for copy in group if option(copy["command"], name) == interface]


def surplus(chain, held):
    """The copies of ``chain`` to end: of the phc2sys that follow one NIC's clock, where there are several, and of that
    NIC's ptp4l, all but one each. The one that stays writes to what is in ``held`` (monitored), if that is so of
    exactly one of each, so that the two belong together; else the newest of each."""
    doubled = []
    for interface in {tuple(option(copy["command"], "-s")) for copy in writers(chain)}:
        following = on_interface(writers(chain), "-s", list(interface))
        serving = on_interface(servers(chain), "-i", list(interface))
        if len(following) > 1:
            doubled += [group for group in (following, serving) if len(group) > 1]
    read = [[copy for copy in group if copy["stdout"] in held] for group in doubled]
    if all(len(group) == 1 for group in read):
        kept = [copy for group in read for copy in group]
    else:
        kept = [max(group, key=lambda copy: copy["start"]) for group in doubled]
    return [copy for group in doubled for copy in group if not any(copy is one for one in kept)]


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
