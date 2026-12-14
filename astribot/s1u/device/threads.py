"""The threads the power service and the cameras run their parts on, and the watch of the ROS master they share."""
import os
import sys
import threading
import time
import traceback
from xmlrpc.client import ServerProxy

MASTER_SECONDS = 0.2  # between looks at the ROS master


def vital(target, *args):
    """``target`` on a thread of its own whose end, for whatever reason, ends the process: kubelet then starts the
    container again, instead of the claim file or the desired state staying as they were with nothing following them."""
    def run():
        try:
            target(*args)
        except BaseException:
            traceback.print_exc()
        finally:
            # Python 3.8 (ROS noetic) buffers stderr to a pipe, and os._exit drops the buffer: say it first.
            print("%s vital thread %s ended" % (time.strftime("%F %T"), getattr(target, "__qualname__", target)),
                  flush=True)
            sys.stderr.flush()
            os._exit(1)
    threading.Thread(target=run, daemon=True).start()


def again(target, *args):
    """``target`` on a thread of its own whose end starts this program anew, in its own container at once."""
    def run():
        target(*args)
        os.execv(sys.executable, [sys.executable, *sys.argv])
    threading.Thread(target=run, daemon=True).start()


def watch_master(uri, caller):
    """Until the ROS master this program subscribed at is another one (it restarted): the subscriptions are gone with
    the old master, and rospy does not subscribe again at a new one."""
    first = None
    while True:
        try:
            pid = ServerProxy(uri).getPid(caller)[2]
        except OSError:  # the master is down
            pid = first
        first = first or pid
        if pid != first:
            print("the ROS master at %s restarted (process %s, was %s)" % (uri, pid, first), flush=True)
            return
        time.sleep(MASTER_SECONDS)
