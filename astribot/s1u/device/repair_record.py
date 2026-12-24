"""The repair pipeline's record (repair.py): the pipeline under way, kept on the host so that this service goes on with
it after a restart, what the robot showed at each step, the silent motors its call keeps the driver off for, and the
log of the pipelines that ended."""
import json
import threading
import time
from dataclasses import asdict, dataclass, field
from typing import List, Optional

import kube
from fault import Fault, noted

STEPS = ("limit", "driver", "power", "reboot", "call")  # the record names a step to come or tried by its index
LIMIT, DRIVER, POWER, REBOOT, CALL = range(len(STEPS))
CALLED = ("called", "acknowledged")
HISTORY_LINES, HISTORY_BRIEF = 200, 5
EVIDENCE_CHARACTERS = 1200
PRIVATE = ("next", "kind", "silent", "silent_label")  # of the record, not on the Node


def evidence(monitor, annotations):
    """What the robot shows now, for the record of a step: the cameras that are not ok, the self-check's failures,
    the vendor's error codes."""
    cameras = noted(annotations, "rlark.io/cameras").get("cameras", {})
    found = dict(cameras={view: {key: camera.get(key) for key in ("state", "last_result", "diagnosis")}
                          for view, camera in cameras.items() if camera.get("state") != "ok"},
                 self_check=noted(annotations, "rlark.io/self-check").get("failed", []),
                 errors=monitor.state()["errors"])
    text = json.dumps({key: value for key, value in found.items() if value}, ensure_ascii=False)
    return text[:EVIDENCE_CHARACTERS]


@dataclass
class Step:
    """One step of a pipeline: when it began and ``ended_at``, what it did (``result``), the ``evidence`` at it, and
    what the fault was after it (``verdict``), where it did not repair it."""
    step: str
    at: float
    ended_at: Optional[float] = None
    result: str = ""
    evidence: str = ""
    verdict: str = ""

    def end(self, result, at):
        self.result, self.ended_at = result, at


@dataclass
class Pipeline:
    """The pipeline under way, or the last one; all but PRIVATE is on the Node."""
    phase: str = "idle"
    cause: str = ""
    steps: List[Step] = field(default_factory=list)
    waiting: str = ""
    started_at: Optional[float] = None
    history: list = field(default_factory=list)  # of the pipelines before, in brief
    part: str = ""  # what the person called is to look at
    next: int = DRIVER  # the step to run
    kind: str = ""  # of fault.KINDS: the fault its first step was for, "" while no step ran
    silent: list = field(default_factory=list)  # the motors found silent under the call
    silent_label: Optional[str] = None  # the desired state's label then


class Record:
    """``now``, the Pipeline; ``path``: the host's file of it; ``log``: the host's file of the pipelines that ended;
    ``desired``: the robot's desired_state.DesiredState."""

    def __init__(self, path, log, desired, wall=time.time):
        self.path, self.log, self.desired, self.wall = path, log, desired, wall
        self.now = Pipeline()
        # {kind: (index, at)}: the last step of the last pipeline that ran any for that kind, and when it ended. Of each
        # kind, since one bad camera is a stuck camera and a failed self-check by turns.
        self.tried = {}
        self.fault = Fault()  # the one under repair, whose text is the record's cause
        self.saving = threading.Lock()  # the step's thread writes too
        if path.exists():
            self.resume(json.loads(path.read_text()))

    def resume(self, kept):
        """The record as it was ``kept``; what it does not say is not known any more. A step this service was restarted
        under is judged as any."""
        self.now = Pipeline(**dict(kept["now"], steps=[Step(**step) for step in kept["now"]["steps"]]))
        self.tried, fault = kept.get("tried", {}), kept.get("fault", {})
        self.fault = Fault(tuple(map(tuple, fault.get("causes", ()))), tuple(fault.get("codes", ())))
        if self.now.phase == "acting":
            step = self.now.steps[-1]
            step.end(step.result or "the power service restarted during it", self.wall())
            self.now.phase = "verifying"

    def save(self):
        with self.saving:
            kube.replace(str(self.path), json.dumps(dict(now=asdict(self.now), tried=self.tried,
                                                         fault=vars(self.fault)), ensure_ascii=False))

    def begin(self):
        """A pipeline of its own."""
        now = self.now
        now.phase, now.steps, now.waiting, now.started_at = "waiting", [], "", self.wall()
        now.part, now.kind, now.silent, now.silent_label = "", "", [], None

    def blame(self, fault):
        """``fault`` is what is repaired from now on."""
        self.fault, self.now.cause = fault, str(fault)

    def driver_refusal(self):
        """Why the driver stays off, or "": for a silent motor that someone is called to. Started again whenever the
        motor answers for a moment, it moves an arm on a joint that can drop out. The desired state set again at RLark
        says that it was repaired."""
        called_for = self.now.silent if self.now.phase in CALLED else []
        held = called_for and self.now.silent_label == self.desired.label
        return "silent motor: set the desired state again after the repair" if held else ""

    def held_silent(self):
        """The motors found silent under the call, until their driver may start."""
        return self.now.silent if self.driver_refusal() else []

    def hold_silent(self, fault):
        """The driver held off for the silent motors of ``fault`` as well."""
        if fault.silent_motors:
            held = self.held_silent()
            self.now.silent_label = self.desired.label
            self.now.silent = held + [code for code in fault.silent_motors if code not in held]

    def add_step(self, index, shown=""):
        """The step ``index`` of STEPS begun, with the evidence ``shown`` at it."""
        step = Step(STEPS[index], self.wall(), evidence=shown)
        self.now.steps.append(step)
        return step

    def end(self):
        """The fault is gone: the pipeline in the log."""
        self.now.phase = "repaired"
        brief = dict(started_at=self.now.started_at, cause=self.now.cause, phase=self.now.phase,
                     steps=[step.step for step in self.now.steps])
        self.now.history = (self.now.history + [brief])[-HISTORY_BRIEF:]
        lines = self.log.read_text().splitlines()[-(HISTORY_LINES - 1):] if self.log.exists() else []
        whole = {key: value for key, value in asdict(self.now).items() if key != "history"}
        kube.replace(str(self.log), "\n".join(lines + [json.dumps(whole, ensure_ascii=False)]) + "\n")

    def report(self):
        """What the Node shows of it."""
        return {key: value for key, value in asdict(self.now).items() if key not in PRIVATE}
