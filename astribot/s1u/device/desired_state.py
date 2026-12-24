"""What an S1U is wanted to be (off | powered | ready), kept on the host for while the API server is away. A Run that
uses the robot wants it ready until a person sets it again; one the robot was lowered under does not get it back
meanwhile."""
import json

import kube

DESIRED = ("off", "powered", "ready")
WANTED = "rlark.io/robot-power"  # the Node's label of it


class DesiredState:
    """``state``; ``applied``, the one the robot was last lowered to; ``label``, the Node's label as last read (None:
    never read, the robot is left as it is); ``used``, the label a Run used the robot under (wanted ready while it still
    reads that); ``yielded``, the Run a person lowered the robot under. The caller of what changes it holds Power's
    lock."""

    def __init__(self, record):
        self.record = record
        kept = dict(desired="ready", applied="ready", label=None, used=None, yielded=None)
        if record.exists():
            kept.update(json.loads(record.read_text()))
        self.state, self.applied, self.label = kept["desired"], kept["applied"], kept["label"]
        self.used, self.yielded = kept["used"], kept["yielded"]

    def keep(self, state, applied):
        self.state, self.applied = state, applied
        kube.replace(str(self.record), json.dumps(dict(
            desired=state, applied=applied, label=self.label, used=self.used, yielded=self.yielded)) + "\n")

    def read(self, label, holder):
        """The Node's ``label`` ("<state>" or "<state>.<when>"; anything else reads ready), the robot held by the Run
        ``holder``: whether it was set anew."""
        if label != self.used:
            self.used = None  # set again at RLark since the Run: the label's state is in force
        state = label.split(".")[0]
        if self.used is not None or state not in DESIRED:
            state = "ready"
        if state == self.state and label == self.label:
            return False
        self.label, self.yielded = label, holder if state != "ready" else None
        # A press lowers the robot to its state even if it was lowered to it before: it may have been started at
        # the vendor's page since. applied "ready" stands for "not lowered since the press" (ready lowers nothing).
        self.keep(state, self.applied if state == "ready" else "ready")
        return True

    def use(self):
        """A Run uses the robot: wanted ready from now on, until its desired state is set again at RLark."""
        self.used = self.label
        self.keep("ready", "ready")
