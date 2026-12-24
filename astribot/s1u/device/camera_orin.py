"""The cameras' files shared with the orin container (orin/orin_cameras.py): what is asked of it, its answers, and where
it found each camera on the Orin's USB."""
import json
import uuid
from pathlib import Path

import kube

# Each view by the vendor driver's name of its camera, in the wall's order.
VENDOR = {"head": "head_rgbd", "torso": "torso_rgbd",
          "wrist_left": "left_wrist_rgbd", "wrist_right": "right_wrist_rgbd"}
VIEWS = tuple(VENDOR)
ANSWER_SECONDS = 300.0  # the orin container's answer is waited for this long


class OrinRequest:
    """One ``action`` (reset, diagnose) asked of the orin container through ``directory``, one request at a time;
    ``views``: the cameras it is asked for and has not answered yet."""

    def __init__(self, directory, action):
        self.request, self.result = (Path(directory) / (action + name) for name in ("-request", "-result"))
        self.withdraw()  # an earlier run's request, which nobody waits for

    def ask(self, views, now):
        self.id, self.at, self.views = uuid.uuid4().hex, now, views
        kube.replace(str(self.request), json.dumps(dict(id=self.id, cameras=[VENDOR[view] for view in views])) + "\n")

    def withdraw(self):
        self.views = []
        self.request.unlink(missing_ok=True)

    def answer(self, now):
        """(the cameras asked for, the orin container's result): None while it is awaited, {} for one that did not come
        in time. The request is taken back once answered or no longer waited for: each is done once."""
        try:
            result = json.loads(self.result.read_text())
        except (OSError, ValueError):  # none yet, or being written
            result = {}
        if result.get("id") != self.id:
            if now - self.at < ANSWER_SECONDS:
                return None
            result = {}
        views = self.views
        self.withdraw()
        return views, result


def usb_devices(directory):
    """Each camera's USB device by the vendor's name as last found, None before the first look."""
    try:
        return json.loads((Path(directory) / "usb").read_text())
    except OSError:
        return None
