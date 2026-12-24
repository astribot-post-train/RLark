"""What is wrong with the robot, for the repair pipeline (repair.py): its fault, read from the Node's labels and
annotations and the power service, and the cameras their ladder gave up."""
import json
from dataclasses import dataclass

from camera_reasons import code_of
from motors import MOTOR_SILENT

# The kinds of a fault's causes, each as it stands in the cause's text; the first of a fault's is what makes it the same
# one again: its text also names codes and positions, and the failures that came with it.
PAST_LIMIT = "past its limit"
ROBOT_FAILED = "self-check failed: "  # on more than cameras, and on what: the driver serves no joints, say
CAMERA = "camera"
HARDWARE = "hardware errors"
# The vendor's control process (power_service.CONTROL_PORT), which every movement goes through, not answering while the
# robot is wanted home: a restart of the driver does not bring it back, the vendor's restart of the robot does.
CONTROL_GONE = "the vendor's control process does not answer"
DRIVER_DOWN = "the driver does not stay up"
CHECK_FAILED = "self-check failed"
KINDS = (PAST_LIMIT, ROBOT_FAILED, CAMERA, HARDWARE, CONTROL_GONE, DRIVER_DOWN, CHECK_FAILED)
DRIVER_ATTEMPTS = 3
CAMERA_ITEM = "相机 "  # how the self-check names its item of a camera


@dataclass(frozen=True)
class Fault:
    """``causes``: (kind, text) of each; ``codes``: the vendor's error codes. False: nothing is wrong."""
    causes: tuple = ()
    codes: tuple = ()

    def __bool__(self):
        return bool(self.causes)

    def __str__(self):
        return "; ".join(text for _, text in self.causes)

    @property
    def kinds(self):
        return {kind for kind, _ in self.causes}

    @property
    def kind(self):
        return next(kind for kind in KINDS if kind in self.kinds)

    @property
    def silent_motors(self):
        """The vendor's error codes when each is of a silent motor, else none."""
        return self.codes if all(MOTOR_SILENT.fullmatch(code) for code in self.codes) else ()

    @property
    def only_cameras(self):
        return CAMERA in self.kinds and self.kinds <= {CAMERA, CHECK_FAILED}


CAMERA_STUCK = Fault(((CAMERA, "camera stuck"),))
CAMERAS_DARK = Fault(((CAMERA, "cameras still without frames"),))
DRIVER_FELL = Fault(((DRIVER_DOWN, DRIVER_DOWN),))


def hardware_fault(codes):
    return Fault(((HARDWARE, "%s %s" % (HARDWARE, ",".join(codes))),), tuple(codes)) if codes else Fault()


def fault_in(kept):
    """The fault under repair in the pipeline's record ``kept``, for a service that starts under it."""
    if "fault" not in kept:  # written by an image before the fault itself was kept
        return kept_fault(kept["now"]["cause"])
    return Fault(tuple(map(tuple, kept["fault"]["causes"])), tuple(kept["fault"]["codes"]))


def kept_fault(text):
    """The fault that ``text`` says."""
    causes = tuple((next(kind for kind in KINDS if kind in cause), cause) for cause in text.split("; ")) if text else ()
    codes = [cause[len(HARDWARE) + 1:].split(",") for kind, cause in causes if kind == HARDWARE]
    return Fault(causes, tuple(codes[0]) if codes else ())


def fault_of(monitor, home, rising, labels, annotations):
    """Why the robot needs repair now, by its ``monitor``, its desired ``home`` (desired_home.DesiredHome), the step up
    under way (``rising``, convergence.StepUp) and its Node."""
    found = []
    if labels.get("rlark.io/camera-state") == "stuck":
        found.append(CAMERA_STUCK)
    if labels.get("rlark.io/self-check-state") == "failed":
        found.append(self_check_fault(labels, annotations))
    if monitor.summary() == "fault":
        found.append(hardware_fault(monitor.state()["errors"]))
    if home.waiting == "control_unknown":
        found.append(Fault(((CONTROL_GONE, CONTROL_GONE),)))
    if rising.action == "driver_on" and rising.attempts >= DRIVER_ATTEMPTS:
        found.append(DRIVER_FELL)
    found.append(Fault(tuple((PAST_LIMIT, "%s joint %d at %.3f is past its limit" % joint)
                             for joint in monitor.past_limit)))
    return Fault(sum((fault.causes for fault in found), ()), sum((fault.codes for fault in found), ()))


def self_check_fault(labels, annotations):
    """What the failed self-check says beside the cameras. A camera on its own ladder, or given up by it, accounts for
    the self-check's cameras and nothing else. The round without motor power fails on the vendor's software while a
    robot boots, its cameras still to come."""
    check = noted(annotations, "rlark.io/self-check")
    others = [item["name"] for item in check.get("failed", []) if not item["name"].startswith(CAMERA_ITEM)]
    if others and check["round"] == "powered":
        return Fault(((ROBOT_FAILED, ROBOT_FAILED + "、".join(others)),))
    if labels.get("rlark.io/camera-state") == "recovering":
        return Fault()
    return Fault(((CHECK_FAILED, CHECK_FAILED),))


def noted(annotations, name):
    """The JSON object of the Node's annotation ``name``, empty before it was first written."""
    return json.loads(annotations.get(name, "{}"))


def self_checked_at(annotations):
    return noted(annotations, "rlark.io/self-check").get("checked_at") or 0.0


def stuck_cameras(annotations):
    """{view: camera} of the cameras the ladder gave up, also one that sends for a moment."""
    return {view: camera for view, camera in noted(annotations, "rlark.io/cameras").get("cameras", {}).items()
            if camera.get("step") == 3}


def all_stuck_for(annotations, reasons):
    """Whether the ladder gave up a camera, and every one it did for one of ``reasons`` (codes of camera_reasons.py)."""
    stuck = stuck_cameras(annotations).values()
    return bool(stuck) and all(code_of(camera) in reasons for camera in stuck)


def camera_parts(annotations):
    """The stuck cameras and why, in words."""
    parts = []
    for view, camera in stuck_cameras(annotations).items():
        said = [camera.get("last_result"), camera.get("usb_advice")]
        parts.append("%s：%s" % (view, "；".join(dict.fromkeys(filter(None, said)))))
    return parts
