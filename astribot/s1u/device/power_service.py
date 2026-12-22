"""The S1U's power service, a container of the Addon s1u-robot; the whole description is astribot/docs/s1u-robot.md.

On the Unix socket S1U_SERVICE_SOCKET (RLark decides who may press and records who did):
    GET  /power          the state (robot_state), restart, desired, waiting, station, station_mark, calling
    POST /power          {action: power_on | power_off | driver_on | driver_off | restart | bring_up | shut_down,
                         force, reason}: 200 sent; 409 {reason} refused; 400; 503 vendor failed; 504 not reached
    POST /pose           {action: check | start (with the check's before) | stop} the home movement, or the roll call
    POST /station/pose   the same for a Station, with the Node's uid it was granted for
"""
import ctypes
import json
import os
import select
import signal
import socketserver
import sqlite3
import sys
import threading
import time
from http.client import HTTPException
from http.server import BaseHTTPRequestHandler
from pathlib import Path
from xmlrpc.client import ServerProxy

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import host  # noqa: E402
import kube  # noqa: E402
from camera_driver import SERVICE as CAMERA_SERVICE, restart_camera_driver  # noqa: E402
from node_link import CALL, follow  # noqa: E402
from pose import Pose  # noqa: E402
from power import LOOK_SECONDS, SERVICES, Power  # noqa: E402
from repair import Repair  # noqa: E402
from roll_call import Adapter as RollCallAdapter, RollCall  # noqa: E402
from threads import again, vital, watch_master  # noqa: E402

TOPIC = "/astribot_error_code/multi_error_code"
HARDWARE_TOPIC, DRIVER_TOPIC = "/astribot_error_code/device_driver", "/astribot_error_code/control_driver"
HARDWARE_SERVICE = "/hardware_request_service"
PIDFD_OPEN = 434  # the system call (Python 3.8 has no os.pidfd_open)
CONTROL_PORT = 5143  # the vendor's control process
STATION, STATION_MARK, CALL_MUTE = "rlark.io/station", "rlark.io/station-mark-set", "rlark.io/robot-call-mute"


class Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True


def current_station_node_uid():
    metadata = kube.node_metadata(timeout=3)
    if metadata.get("deletionTimestamp"):
        return None
    return metadata["uid"]


def power_report(power):
    """What GET /power answers."""
    labels, annotations = power.node.get("labels", {}), power.node.get("annotations", {})
    mark, repair_calls = annotations.get(STATION_MARK), power.repair.calling()
    calling = annotations.get(CALL) == "true" or repair_calls
    return dict(power.state(), restart=power.restart.now, desired=power.desired, waiting=power.waiting,
                station=labels.get(STATION), station_mark=json.loads(mark) if mark else None,
                # The label CALL_MUTE silences every call, manual and the repair's: the red lamp alone.
                calling=calling, call_voice=calling and labels.get(CALL_MUTE) != "true",
                call_reason=power.repair.now["cause"] if repair_calls else "")


def stop_pose(pose):
    """(HTTP status, body) of the stop button."""
    moving = pose.moving
    if not pose.stop():
        return 503, dict(detail="the vendor did not take pose_stop")
    if pose.roll_call and pose.roll_call.active():
        return 503, dict(reason="roll_call_stop_unconfirmed")
    return 200, dict(moving=moving)


def press_roll_call(pose, body):
    """(HTTP status, body) of one of the roll call's actions."""
    if not pose.roll_call:
        return 409, dict(reason="roll_call_unavailable")
    try:
        return pose.roll_call.request(body)
    except sqlite3.Error as error:
        print("roll call could not read or persist its state: %s" % error, flush=True)
        return 503, dict(reason="roll_call_storage_unavailable")


def press_pose(pose, body, user):
    """(HTTP status, body) of one press of the home movement by ``user``."""
    action, before = body.get("action"), body.get("before")
    if action == "check":
        status, answer = pose.check(take=True)
    elif action == "start" and isinstance(before, (int, float)):
        status, answer = pose.start(before, take=True)
    elif action == "stop":
        status, answer = stop_pose(pose)
    else:
        return 400, dict(detail="action must be check, start (with the check's before) or stop")
    if action != "check" or status != 200:
        print("%s pose %s by %s: %s %s" % (time.strftime("%F %T"), action, user, status,
                                           answer.get("reason") or answer.get("detail") or ""), flush=True)
    return status, answer


def press_power(power, body, user):
    """(HTTP status, body) of one power button pressed by ``user``."""
    action, force, reason = body.get("action"), bool(body.get("force")), body.get("reason") or ""
    if action not in (*SERVICES, "bring_up", "shut_down"):
        return 400, dict(detail="unsupported action")
    status, answer = power.act(action, force, str(reason))
    # Every press and what became of it; who pressed is RLark's record (the header it sets).
    print("%s %s force=%s reason=%r by %s: %s %s" % (
        time.strftime("%F %T"), action, force, reason, user, status,
        answer.get("reason") or answer.get("detail") or "sent"), flush=True)
    return status, answer


class PowerHandler(BaseHTTPRequestHandler):
    """The socket's requests; handler() gives it ``power``, ``pose`` and ``read_station_uid``."""

    def reply(self, status, body):
        data = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path != "/power":
            return self.reply(404, dict(detail="no such path"))
        self.reply(200, power_report(self.power))

    def do_POST(self):
        if self.path == "/power":
            self.reply(*press_power(self.power, self.body(), self.user()))
        elif self.path == "/pose":
            self.press_pose(self.body())
        elif self.path == "/station/pose":
            self.press_station_pose()
        else:
            self.reply(404, dict(detail="no such path"))

    def body(self):
        return json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))) or b"{}")

    def user(self):
        return self.headers.get("X-Remote-User", "?")

    def press_pose(self, body):
        if body.get("action") in ("roll_call", "roll_call_check", "roll_call_status", "roll_call_stop"):
            return self.reply(*press_roll_call(self.pose, body))
        self.reply(*press_pose(self.pose, body, self.user()))

    def press_station_pose(self):
        """press_pose for the Node instance it was granted for, and no other of the same name."""
        try:
            size = int(self.headers.get("Content-Length", "0"))
            if not 0 < size <= 4096:
                return self.reply(400, dict(detail="invalid request body size"))
            body = json.loads(self.rfile.read(size))
        except (ValueError, OSError):
            return self.reply(400, dict(detail="invalid JSON body"))
        if not isinstance(body, dict) or not isinstance(body.get("node_uid"), str) or not body["node_uid"]:
            return self.reply(400, dict(detail="node_uid required"))
        try:
            live_uid = self.read_station_uid()
        except (OSError, ValueError, KeyError, TypeError, HTTPException):
            return self.reply(503, dict(detail="current node identity unavailable"))
        if live_uid != body["node_uid"]:
            return self.reply(409, dict(detail="node instance changed"))
        self.press_pose(body)

    def address_string(self):
        return "unix"

    def log_message(self, *arguments):
        pass


def handler(power, pose, read_station_uid=current_station_node_uid):
    return type("Handler", (PowerHandler,), dict(power=power, pose=pose, read_station_uid=staticmethod(read_station_uid)))


def repair_refusal(power):
    """Why the repair pipeline may not touch the robot now, or ""."""
    state, lease = power.state(), host.maintenance()
    if not state["monitor"]:
        return "the vendor's system monitor does not answer"
    if state["emergency_stop"]:
        return "emergency stop"
    if lease is None:
        return "the node tuner has not spoken since the boot"
    if lease["kind"]:
        return "maintenance: %s" % lease["why"]
    return "restart %s under way" % power.restart.now["id"] if power.restart.running() else ""


def driver_process(master, caller="/s1u_power"):
    """The process of the driver's node now (the publisher of DRIVER_TOPIC), or None: none, or one that is gone."""
    published = dict(master.getSystemState(caller)[2][0])
    for name in published.get(DRIVER_TOPIC, []):
        try:
            return ServerProxy(master.lookupNode(caller, name)[2]).getPid(caller)[2]
        except OSError:  # a registration its process left behind
            continue
    return None


def watch_driver(power, process):
    """Tells ``power`` the end of the driver's process the moment it ends: ``process()`` is its process now or None."""
    system_call = ctypes.CDLL(None, use_errno=True).syscall
    while True:
        try:
            found = process() if power.state()["driver"] else None
        except Exception:  # the master is not there, or answers something else
            found = None
        descriptor = system_call(PIDFD_OPEN, found, 0) if found else -1
        if descriptor < 0:
            time.sleep(LOOK_SECONDS)
            continue
        power.process = found
        ended = select.poll()
        ended.register(descriptor, select.POLLIN)
        ended.poll()
        os.close(descriptor)
        power.ended()
        print("%s the driver's process %d ended" % (time.strftime("%F %T"), found), flush=True)


def serve(path, requests):
    """The Unix socket ``path`` answered by the handler class ``requests``, for root alone."""
    path.parent.mkdir(parents=True, exist_ok=True)
    path.unlink(missing_ok=True)
    server = Server(str(path), requests)
    os.chmod(path, 0o600)
    threading.Thread(target=server.serve_forever, daemon=True).start()


def main():
    profile = kube.profile(os.environ["S1U_NODE_PROFILE"])
    # Off the SDK core and the device layer's CPUs, which kubelet's pool for Pods holds too: the device layer's VR and
    # recording threads keep them to themselves.
    os.sched_setaffinity(0, kube.cpus(profile["S1U_KUBERNETES_CPUS"]))
    os.environ.update(ROS_MASTER_URI="http://%s:11311" % profile["S1U_ROS_IP_ADDRESS"], ROS_IP=profile["S1U_ROS_IP_ADDRESS"])
    import rospy
    from std_msgs.msg import Int32MultiArray, String
    from std_srvs.srv import SetBool

    def call(name, value):
        rospy.wait_for_service(name, timeout=2.0)
        reply = rospy.ServiceProxy(name, SetBool)(value)
        return reply.success, reply.message

    def tell(*event):
        """An Event on a thread of its own: the pipeline looks on the convergence's, which a slow API server must not
        hold."""
        threading.Thread(target=kube.event, args=("s1u-power",) + event, daemon=True).start()

    record = Path(os.environ["S1U_POWER_STATE"])
    record.parent.mkdir(parents=True, exist_ok=True)
    master = ServerProxy(os.environ["ROS_MASTER_URI"])
    power = Power(call, record, float(profile["S1U_DRIVER_STOP_SECONDS"]),
                  lambda: master.lookupService("/s1u_power", HARDWARE_SERVICE)[0] == 1)
    power.repair = Repair(power, lambda: restart_camera_driver(lambda value: call(CAMERA_SERVICE, value)), tell,
                          lambda: repair_refusal(power), record.with_name("repair.json"), record.with_name("repairs.jsonl"))
    pose = Pose(power, (profile["S1U_ROS_IP_ADDRESS"], CONTROL_PORT))
    try:
        pose.roll_call = RollCall(pose, record.with_name("roll-call.db"), RollCallAdapter())
    except sqlite3.Error as error:
        print("roll call unavailable: %s" % error, flush=True)
    signal.signal(signal.SIGTERM, lambda *_: (pose.terminate(), os._exit(0)))
    vital(pose.serve)
    if pose.roll_call:
        vital(pose.roll_call.serve)
    # The socket first: with the robot's master down the state says so (monitor false), it is not missing.
    path = Path(os.environ["S1U_SERVICE_SOCKET"])
    serve(path, handler(power, pose))
    rospy.init_node("s1u_power", disable_signals=True)  # waits for the master
    rospy.Subscriber(TOPIC, String, lambda message: power.receive(message.data), queue_size=1)
    rospy.Subscriber(HARDWARE_TOPIC, Int32MultiArray, lambda message: power.hardware(message.data), queue_size=1)
    vital(follow, power)
    again(watch_master, os.environ["ROS_MASTER_URI"], "/s1u_power")
    vital(watch_driver, power, lambda: driver_process(ServerProxy(os.environ["ROS_MASTER_URI"])))
    print("power of this robot on %s" % path, flush=True)
    threading.Event().wait()


if __name__ == "__main__":
    main()
