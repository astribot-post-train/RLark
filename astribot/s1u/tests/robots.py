"""A power service for the tests, wired as power_service.main wires it: a home movement that never ran and a repair
pipeline with nothing to repair."""
import pose
import power
import repair


def power_of(call, directory, driver_stop_seconds=0.0):
    """power.Power keeping its files in ``directory``, whose vendor answers ``call``."""
    service = power.Power(call, directory / "power.json", driver_stop_seconds, lambda: True)
    service.repair = repair.Repair(service, lambda: None, lambda *event: None, lambda: "", directory / "repair.json",
                                   directory / "repairs.jsonl")
    pose.Pose(service, None).moving = False
    return service
