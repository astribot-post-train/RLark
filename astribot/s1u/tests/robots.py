"""A power service for the tests, with a home movement that never ran and a repair
pipeline with nothing to repair."""
import power
from pose import Pose
from roll_call import NoRollCall
from roll_call_record import UnderWay


def power_of(call, directory, driver_stop_seconds=0.0):
    """power.Power keeping its files in ``directory``, whose vendor answers ``call``."""
    service = power.Power(call, directory / "power.json", driver_stop_seconds, lambda: True, control_address=None,
                          roll_call=lambda pose, refusal: NoRollCall(), restart_cameras=lambda: None,
                          event=lambda *event: None)
    service.repair.refusal = lambda: ""
    service.pose.mover.moving = False
    return service


def pose_of(service, address):
    """The pose of ``service``'s robot as its start leaves it, by the vendor's control process at ``address``."""
    pose = Pose(service.robot, service.restart.running, address, UnderWay())
    service.robot.before_lowering = pose.give_way
    return pose
