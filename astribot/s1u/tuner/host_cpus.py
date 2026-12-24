#!/usr/bin/env python3
"""The CPUs the host's own threads run on: node_profile.sh runs it as root in the host's PID namespace, and installs it
as /usr/local/sbin/rlark-s1u-host-cpus for the boot unit and for park.

    move     takes every thread of the host off the device layer's CPUs (--device), systemd itself among them, whose
             children inherit it; the --units (kubelet and its container runtime) go to --kubernetes
    check    changes nothing
    reset    gives the host's threads back the CPUs the kernel gives them

Left alone: kernel threads and the Pods'. The vendor driver's realtime threads belong on --realtime, where they pin
themselves until a CPU shield of the vendor's teleoperation moves them. Prints "NAME:THREADS ..." of those moved (check:
those move would move). Standard library only (the host's python3)."""
import argparse
import glob
import os
from collections import Counter
from typing import NamedTuple

PF_KTHREAD = 0x00200000


def cpus(text):
    """The CPUs of a list such as "0-2,16-19"."""
    ranges = [part.split("-") for part in text.split(",") if part]
    return {cpu for ends in ranges for cpu in range(int(ends[0]), int(ends[-1]) + 1)}


def wanted(sets, now, ours, realtime):
    """The CPUs a thread that may run on ``now`` belongs on. ``ours``: of one of the --units; ``realtime``: of the
    driver's realtime threads."""
    if ours:
        return now if now <= sets.kubernetes else sets.kubernetes
    if realtime:
        return now if now <= sets.realtime else sets.realtime
    if now & sets.device:
        return now - sets.device - sets.realtime or sets.host
    return now


class Thread(NamedTuple):
    task: int
    process: str  # its process's name
    cgroups: str
    cpus: set  # those it may run on
    policy: int  # its scheduler's


def host_threads():
    """Every thread of the host but the kernel's and the Pods'."""
    for path in glob.glob("/proc/[0-9]*/task/[0-9]*/stat"):
        _, _, process, _, task, _ = path.split("/")
        task = int(task)
        try:
            flags = int(open(path).read().rsplit(")", 1)[1].split()[6])
            if flags & PF_KTHREAD:
                continue
            name = open("/proc/%s/comm" % process).read().strip()
            cgroups = open("/proc/%s/cgroup" % process).read()
            thread = Thread(task, name, cgroups, os.sched_getaffinity(task), os.sched_getscheduler(task))
        except OSError:  # it ended meanwhile
            continue
        if "kubepods" not in thread.cgroups:
            yield thread


def options():
    parser = argparse.ArgumentParser()
    parser.add_argument("verb", choices=["move", "check", "reset"])
    for name in ("host", "realtime", "device", "kubernetes"):
        parser.add_argument("--" + name, type=cpus, required=True)
    parser.add_argument("--driver", required=True, help="the vendor driver's process name")
    parser.add_argument("--units", type=str.split, required=True)
    return parser.parse_args()


def main():
    asked = options()
    units = tuple("/%s.service" % unit for unit in asked.units)
    kernels = set(range(os.cpu_count())) - cpus(open("/sys/devices/system/cpu/isolated").read().strip())
    moved = Counter()
    for thread in host_threads():
        ours = any(line.endswith(units) for line in thread.cgroups.splitlines())
        if asked.verb == "reset":
            placed_here = thread.cpus == asked.host or (ours and thread.cpus == asked.kubernetes)
            target = kernels if placed_here else thread.cpus
        else:
            realtime = thread.process == asked.driver and thread.policy in (os.SCHED_FIFO, os.SCHED_RR)
            target = wanted(asked, thread.cpus, ours, realtime)
        if target == thread.cpus:
            continue
        if asked.verb != "check":
            try:
                os.sched_setaffinity(thread.task, target)
            except OSError:
                continue
        moved[thread.process] += 1
    print(" ".join("%s:%d" % item for item in sorted(moved.items()))[:300])


if __name__ == "__main__":
    main()
