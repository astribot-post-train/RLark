"""What the cameras' recovery (camera_recovery.py) tells an operator: why it gave a camera up, by a code that the repair
pipeline (fault.py) decides by and in words, and what to check on its USB."""
import re
from typing import NamedTuple


class Reason(NamedTuple):
    """Why the ladder gave a camera up: ``code`` and ``text`` are its record's reason and last_result."""
    code: str
    text: str

    def of(self, *found):
        return self._replace(text=self.text % found)


STUCK = Reason("stuck", "相机需要断电或 USB 复位")
SUSPECT = Reason("suspect", "疑似硬件：USB 复位后 %d 秒又停，需要断电或现场检查接线")
ALL_SILENT = Reason("all_silent", "相机驱动重启后所有相机仍然没有画面")
NO_SERVICE = Reason("no_service", "相机驱动重启不了（%s）：Orin 上的厂商程序没有连上机器人，需要整机重启")
NO_DEVICE = Reason("no_device", "Orin 的 USB 上没有这路相机（camera_info.json 的序列号），hub 端口断电重上也没回来，需要现场查线或断电")
UNANSWERING = Reason("unanswering", "相机在 USB %s 有连接但不应答（USB3 链路坏）：先断整机总电再上电，再依次重插或更换相机的 USB-C 线、换 hub 口、换相机")
RESET_FAILED = Reason("reset_failed", "USB 复位失败（%s），需要断电")
# The head's depth frames come as bursts that fill a USB 3 link: a wrist on the head's root port loses the frames that
# meet one, for seconds at a time and too briefly for the ladder. No step of it helps, only the plugs.
MISWIRED = Reason("miswired", "头部相机与 %s 接在同一个 USB 根口（头部 %s，%s %s），头部深度突发挤掉它的帧：断电后对调头部 hub 的上行插头与单独占一个根口的"
                              "相机插头，使头部单独一个根口，躯干和两个腕部在另一个")

OFF_BUS = (NO_DEVICE.code, UNANSWERING.code)  # the camera is not on the USB
# Off the Orin's USB, or the Orin's vendor service away: neither the robot's driver nor its motors bring the camera
# back.
BEYOND_DRIVER = (NO_DEVICE.code, NO_SERVICE.code)
HANDS = (MISWIRED.code, UNANSWERING.code)  # only hands bring it back: another plug, cable or camera

HEAD_CHECKS = "；依次检查：相机端 USB-C 线、头部 hub 的 3 口、hub 到 Orin 的线（两端）、相机"
# The head's stream stopped on USB errors and was brought back (orin/uvckeep.c): a few frames each time, which the frame
# rate does not show.
STOPPED = "头部相机的数据流近一小时因 USB 错误停了 %d 次，每次都已自动接回、丢了几帧"
NO_DIAGNOSIS = "orin 容器没有回答"


def wiring_advice(paths):
    """Advice for each wrist of ``paths`` (its USB path) on the head's root port."""
    head = paths.get("head", "")
    return {view: MISWIRED.of(view, head, view, path).text for view, path in paths.items()
            if view.startswith("wrist") and path.split(".")[0] == head.split(".")[0]}


def code_of(camera):
    """The code of the Reason in a given-up camera's record on the Node. A record written before the codes, still there
    when a new image starts, says it by how its text begins."""
    if "reason" in camera:
        return camera["reason"]
    said = camera["last_result"] or ""
    return next((reason.code for reason in (NO_DEVICE, NO_SERVICE, MISWIRED, UNANSWERING)
                 if said.startswith(re.split("（|%", reason.text)[0])), None)
