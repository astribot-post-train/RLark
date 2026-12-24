"""The repair pipeline's record (repair.py): the pipeline under way, kept on the host so that this service goes on with
it after a restart, what the robot showed at each step, the silent motors its call keeps the driver off for, and the
log of the pipelines that ended."""
import json
import threading
import time

import kube
from fault import Fault, fault_in, noted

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


class Record:
    """``now``, the pipeline under way, changed in place; ``path``: the host's file of it; ``log``: the host's file of
    the pipelines that ended; ``desired``: the robot's desired_state.DesiredState."""

    def __init__(self, path, log, desired, wall=time.time):
        self.path, self.log, self.desired, self.wall = path, log, desired, wall
        self.now = dict(phase="idle", cause="", steps=[], waiting="", started_at=None, history=[], part="",
                        next=DRIVER,  # the step to run
                        kind="",  # of fault.KINDS: the fault its first step was for, "" while no step ran
                        silent=[],  # the motors found silent under the call
                        silent_label=None)  # the desired state's label then
        # {kind: (index, at)}: the last step of the last pipeline that ran any for that kind, and when it ended. Of each
        # kind, since one bad camera is a stuck camera and a failed self-check by turns.
        self.tried = {}
        self.fault = Fault()  # the one under repair, whose text is the record's cause
        self.saving = threading.Lock()  # the step's thread writes too
        if path.exists():
            self.resume(json.loads(path.read_text()))

    def resume(self, kept):
        """The record as it was ``kept``. A step this service was restarted under is judged as any."""
        self.now.update(kept["now"])
        self.tried = kept.get("tried", {})  # an image before the steps tried were kept wrote none
        self.fault = fault_in(kept)
        if self.now["phase"] == "acting":
            step = self.now["steps"][-1]
            step.update(ended_at=self.wall(), result=step["result"] or "the power service restarted during it")
            self.now["phase"] = "verifying"

    def save(self):
        with self.saving:
            kube.replace(str(self.path), json.dumps(dict(now=self.now, tried=self.tried, fault=vars(self.fault)),
                                                    ensure_ascii=False))

    def begin(self):
        """A pipeline of its own."""
        self.now.update(phase="waiting", steps=[], waiting="", started_at=self.wall(), part="", kind="",
                        silent=[], silent_label=None)

    def blame(self, fault):
        """``fault`` is what is repaired from now on."""
        self.fault, self.now["cause"] = fault, str(fault)

    def driver_refusal(self):
        """Why the driver stays off, or "": for a silent motor that someone is called to. Started again whenever the
        motor answers for a moment, it moves an arm on a joint that can drop out. The desired state set again at RLark
        says that it was repaired."""
        called_for = self.now["silent"] if self.now["phase"] in CALLED else []
        held = called_for and self.now["silent_label"] == self.desired.label
        return "silent motor: set the desired state again after the repair" if held else ""

    def held_silent(self):
        """The motors found silent under the call, until their driver may start."""
        return self.now["silent"] if self.driver_refusal() else []

    def hold_silent(self, fault):
        """The driver held off for the silent motors of ``fault`` as well."""
        if fault.silent_motors:
            held = self.held_silent()
            self.now.update(silent=held + [code for code in fault.silent_motors if code not in held],
                            silent_label=self.desired.label)

    def add_step(self, name, shown):
        """The step ``name`` begun, with the evidence ``shown`` at it."""
        step = dict(step=name, at=self.wall(), ended_at=None, result="", evidence=shown)
        self.now["steps"].append(step)
        return step

    def end(self):
        """The fault is gone: the pipeline in the log."""
        self.now["phase"] = "repaired"
        brief = dict(started_at=self.now["started_at"], cause=self.now["cause"], phase=self.now["phase"],
                     steps=[step["step"] for step in self.now["steps"]])
        self.now["history"] = (self.now["history"] + [brief])[-HISTORY_BRIEF:]
        lines = self.log.read_text().splitlines()[-(HISTORY_LINES - 1):] if self.log.exists() else []
        whole = {key: value for key, value in self.now.items() if key != "history"}
        kube.replace(str(self.log), "\n".join(lines + [json.dumps(whole, ensure_ascii=False)]) + "\n")

    def report(self):
        """What the Node shows of it."""
        return {key: value for key, value in self.now.items() if key not in PRIVATE}
