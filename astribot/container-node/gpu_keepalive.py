"""Keep one GPU of a container node from looking idle: the platform stops a machine whose GPUs average under 5% over an
hour.

container-node runs one per GPU (keepalive and keepaliveHeld in its config.yaml), with CUDA_VISIBLE_DEVICES set to it.
Each does bf16 matmuls for --util of every 100 ms:
- on a free GPU it also holds --hold-gib, and gives everything back while other processes hold over --yield-gib;
- on a GPU a container holds (--held) it takes no memory until the GPU averaged under --idle-util for --settle-minutes.
  From then on it holds about 1 GiB, and stops computing within about a second of the GPU's utilization rising
  --container-util above its own share (the container computes), until the GPU was idle for --quiet-seconds.
"""
import argparse
import collections
import signal
import subprocess
import threading
import time

import torch

parser = argparse.ArgumentParser()
parser.add_argument("--gpu", type=int, required=True)
parser.add_argument("--held", action="store_true", help="a container holds the GPU")
parser.add_argument("--util", type=float, default=0.2, help="busy fraction of each 100 ms cycle")
parser.add_argument("--hold-gib", type=float, default=40.0)
parser.add_argument("--yield-gib", type=float, default=2.0)
parser.add_argument("--idle-util", type=float, default=5.0, help="utilization (%%) under which the GPU counts as idle")
parser.add_argument("--settle-minutes", type=float, default=10.0)
parser.add_argument("--quiet-seconds", type=int, default=30)
parser.add_argument("--container-util", type=float, default=20.0, help="utilization (%%) beyond --util's that stops it")
args = parser.parse_args()

stop = threading.Event()
signal.signal(signal.SIGTERM, lambda *_: stop.set())
signal.signal(signal.SIGINT, lambda *_: stop.set())


def log(message):
    print(time.strftime("%m-%d %H:%M:%S"), f"gpu{args.gpu}", message, flush=True)


def utilization():
    return int(subprocess.check_output(["nvidia-smi", "-i", str(args.gpu), "--query-gpu=utilization.gpu",
                                        "--format=csv,noheader,nounits"], text=True))


def wait_idle(samples, interval):
    """Returns once the last samples of the GPU's utilization, one per interval seconds, average under --idle-util."""
    window = collections.deque(maxlen=samples)
    while not stop.is_set() and (len(window) < samples or sum(window) / samples >= args.idle_util):
        stop.wait(interval)
        window.append(utilization())


def new_buffers():
    return torch.randn(2, 8192, 8192, device="cuda", dtype=torch.bfloat16)


def burst(buffers):
    """One 100 ms cycle of the machine's clock: all GPUs compute at the same moment, so a model spread over them, whose
    every step waits for its slowest GPU, loses that moment once and not once per GPU."""
    stop.wait(0.1 - time.time() % 0.1)
    start = time.monotonic()
    while time.monotonic() - start < 0.1 * args.util:
        torch.matmul(buffers[0], buffers[1])
        torch.cuda.synchronize()


def keep_held():
    wait_idle(int(args.settle_minutes * 6), 10)
    if stop.is_set():
        return
    buffers = new_buffers()
    while not stop.is_set():
        log("busy")
        while not stop.is_set():
            for _ in range(10):
                burst(buffers)
            if utilization() > 100 * args.util + args.container_util:
                break
        log("stopped")
        wait_idle(args.quiet_seconds, 1)


def keep_free():
    buffers = hold = None
    while not stop.is_set():
        free, total = torch.cuda.mem_get_info()
        if total - free - torch.cuda.memory_reserved() > args.yield_gib * 2**30:
            if buffers is not None:
                buffers = hold = None
                torch.cuda.empty_cache()
                log("yielded to another process")
            stop.wait(1)
            continue
        if buffers is None:
            buffers = new_buffers()
            hold = torch.empty(int(args.hold_gib * 2**30) - buffers.nbytes, dtype=torch.uint8, device="cuda")
            log("busy")
        burst(buffers)


if args.held:
    keep_held()
else:
    keep_free()
