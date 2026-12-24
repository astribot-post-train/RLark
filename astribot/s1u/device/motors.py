"""The robot's motors and joints in words, by the vendor's files on the host."""
import functools
import re
from pathlib import Path

import yaml

VENDOR_CONFIG = Path("/vendor-config")  # the host's /etc/astribot_config/controller_config_s1
# Which motor is which on the boards, alike in every version.
MOTOR_MAP = Path("/motor-config/motor_parameter_s1_u_v2.yaml")
# The code of a motor that does not answer its EtherCAT board: the board, and the motor's place among the board's in
# the vendor's motor map (no CAN port, nor CAN id). It comes and goes by itself, and no step here changes that.
MOTOR_SILENT = re.compile(r"122([123])0([0-8])00")
MOTORS = {"astribot_arm_left": "左臂第 %d 关节", "astribot_arm_right": "右臂第 %d 关节", "astribot_torso": "躯干第 %d 关节",
          "astribot_head": "头部第 %d 关节", "astribot_chassis": "底盘第 %d 个轮子", "astribot_gripper_left_v1": "左夹爪",
          "astribot_gripper_right_v1": "右夹爪"}


def joint_name(config, index):
    """The joint ``index`` (from 0, as the vendor counts) of the part with the vendor's controller ``config``, in
    words."""
    name = MOTORS.get(config, config + " 第 %d 关节")
    return name % (index + 1) if "%" in name else name


@functools.lru_cache(maxsize=None)
def motor_of(code):
    """The silent motor of the vendor's ``code`` in words, by the vendor's motor map and controller configs."""
    board, place = map(int, MOTOR_SILENT.fullmatch(code).groups())
    try:
        places = yaml.safe_load(MOTOR_MAP.read_text())["slave_id_to_motor_id"]
        motor = next(motor for motor, at in places.items() if at[:2] == [board - 1, place])
        for config in MOTORS:
            motors = yaml.safe_load((VENDOR_CONFIG / (config + ".yaml")).read_text())["motor_id_list"]
            if motor in motors:
                check = "先查夹爪一端的 48 V 和 CAN 插头" if "gripper" in config else "检查它的 48 V 和 CAN 插头"
                return "%s电机驱动板（电机 %d，板 %d）不应答：断电后%s，再换驱动板" % (
                    joint_name(config, motors.index(motor)), motor, board, check)
    except (OSError, StopIteration):  # not in the vendor's files: named by its place alone
        pass
    return "板 %d 上序号 %d 的电机不应答：断电后检查它的 48 V 和 CAN 插头，再换驱动板" % (board, place)
