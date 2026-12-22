#!/usr/bin/env python3
"""The CPUs the host's own threads run on: node_profile.sh runs it as root in the host's PID namespace, and installs it as
/usr/local/sbin/rlark-s1u-host-cpus for the boot unit and for park.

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

PF_KTHREAD = 0x00200000


def cpus(text):
    """The CPUs of a list such as "0-2,16-19"."""
    return {cpu for part in text.split(",") if part for cpu in range(int(part.split("-")[0]), int(part.split("-")[-1]) + 1)}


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


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("verb", choices=["move", "check", "reset"])
    for name in ("host", "realtime", "device", "kubernetes"):
        parser.add_argument("--" + name, type=cpus, required=True)
    parser.add_argument("--driver", required=True, help="the vendor driver's process name")
    parser.add_argument("--units", type=str.split, required=True)
    options = parser.parse_args()
    units = tuple("/%s.service" % unit for unit in options.units)
    kernels = set(range(os.cpu_count())) - cpus(open("/sys/devices/system/cpu/isolated").read().strip())
    moved = Counter()
    for path in glob.glob("/proc/[0-9]*/task/[0-9]*/stat"):
        _, _, process, _, task, _ = path.split("/")
        task = int(task)
        try:
            flags = int(open(path).read().rsplit(")", 1)[1].split()[6])
            if flags & PF_KTHREAD:
                continue
            group, name = open("/proc/%s/cgroup" % process).read(), open("/proc/%s/comm" % process).read().strip()
            now, policy = os.sched_getaffinity(task), os.sched_getscheduler(task)
        except OSError:  # it ended meanwhile
            continue
        if "kubepods" in group:
            continue
        ours = any(line.endswith(units) for line in group.splitlines())
        if options.verb == "reset":
            target = kernels if now == options.host or ours and now == options.kubernetes else now
        else:
            realtime = name == options.driver and policy in (os.SCHED_FIFO, os.SCHED_RR)
            target = wanted(options, now, ours, realtime)
        if target == now:
            continue
        if options.verb != "check":
            try:
                os.sched_setaffinity(task, target)
            except OSError:
                continue
        moved[name] += 1
    print(" ".join("%s:%d" % item for item in sorted(moved.items()))[:300])


if __name__ == "__main__":
    main()
