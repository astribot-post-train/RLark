"""A power service for the tests, with a home movement that never ran and a repair
pipeline with nothing to repair."""
import power


def power_of(call, directory, driver_stop_seconds=0.0):
    """power.Power keeping its files in ``directory``, whose vendor answers ``call``."""
    service = power.Power(call, directory / "power.json", driver_stop_seconds, lambda: True, control_address=None,
                          restart_cameras=lambda: None, event=lambda *event: None)
    service.repair.refusal = lambda: ""
    service.pose.moving = False
    return service
