"""The repair pipeline's limit step (repair.py): the joints past their limits moved back. The driver refuses to start
with them there, and no restart or power cycle moves them: their limits are widened in the vendor's files, the robot is
moved home, and the files are put back."""
import json
import math
import re
import time
from pathlib import Path

import motors

# The vendor's file as it was while the limit step has it widened; a second arm's is limit-kept1.json beside it.
LIMIT_KEPT = Path("/state/limit-kept.json")
LIMIT_SLACK = 0.1  # rad past where the joint stands: the driver's own check lets it be some 0.03 past its limit
HOME_SECONDS = 60.0


def put_back():
    """The vendor's controller configs as they were before the limit step widened them, also after this service
    restarted under the step."""
    for record in LIMIT_KEPT.parent.glob(LIMIT_KEPT.stem + "*.json"):
        kept = json.loads(record.read_text())
        Path(kept["path"]).write_text(kept["text"])
        record.unlink()


def widen(path, joint, position):
    """The limit of ``joint`` in the vendor's controller config ``path`` moved LIMIT_SLACK past ``position``."""
    key = "joint_upper_position:\n" if position > 0 else "joint_lower_position:\n"
    head, rest = path.read_text().split(key, 1)
    lines = rest.split("\n")
    lines[joint] = re.sub(r"-?[\d.]+$", "%.3f" % (position + math.copysign(LIMIT_SLACK, position)), lines[joint])
    path.write_text(head + key + "\n".join(lines))


def bring_back(robot, pose, sleep):
    """The step on the ``robot`` (robot.Robot) and its ``pose`` (pose.Pose); an exception unless it ends with the driver
    up."""
    past_limit = robot.monitor.past_limit
    paths = {motors.VENDOR_CONFIG / ("%s.yaml" % arm) for arm, _, _ in past_limit}
    for number, path in enumerate(paths):
        record = LIMIT_KEPT.with_name("%s%s.json" % (LIMIT_KEPT.stem, number or ""))
        record.write_text(json.dumps(dict(path=str(path), text=path.read_text())))
    try:
        for arm, joint, position in past_limit:
            widen(motors.VENDOR_CONFIG / ("%s.yaml" % arm), joint, position)
        robot.lower(False, sleep)
        robot.bring_up(sleep)
        move_home(pose, sleep)
    finally:
        put_back()
    robot.lower(False, sleep)  # started anew under the limit put back
    robot.bring_up(sleep)


def move_home(pose, sleep):
    """The home movement within HOME_SECONDS, this step's or one under way; an exception unless the robot arrives."""
    until = time.monotonic() + HOME_SECONDS
    status, answer = pose.check(take=True)
    while status != 200 and time.monotonic() < until:  # the vendor's control builds its robot after a start
        sleep(1.0)
        status, answer = pose.check(take=True)
    if status == 200:
        status, answer = pose.start(answer["before"], take=True)
    if status != 202 and answer["reason"] != "moving":  # one under way moves it home too, and reports for itself
        raise RuntimeError("home: %s" % answer["reason"])
    while pose.mover.moving and time.monotonic() < until:
        sleep(0.1)
    if pose.mover.report["phase"] != "arrived":
        raise RuntimeError("home: %s %s" % (pose.mover.report["phase"], pose.mover.report["reason"]))
