"""The cameras' files shared with the orin container (orin/orin_cameras.py): what is asked of it, its answers, and where
it found each camera on the Orin's USB."""
import json
import uuid
from pathlib import Path
from typing import NamedTuple

import kube

# Each view by the vendor driver's name of its camera, in the wall's order.
VENDOR = {"head": "head_rgbd", "torso": "torso_rgbd",
          "wrist_left": "left_wrist_rgbd", "wrist_right": "right_wrist_rgbd"}
VIEWS = tuple(VENDOR)
ANSWER_SECONDS = 300.0  # the orin container's answer is waited for this long


class Asked(NamedTuple):
    """What the orin container was asked for, when and for which cameras."""
    id: str
    at: float
    views: list


class OrinRequests:
    """The requests in ``directory``, one of each action (reset, diagnose) at a time."""

    def __init__(self, directory):
        self.directory = Path(directory)
        for action in ("reset", "diagnose"):  # an earlier run's request, which nobody waits for
            self.withdraw(action)

    def ask(self, action, views, now):
        """The orin container asked to ``action`` the cameras ``views``."""
        asked = Asked(uuid.uuid4().hex, now, views)
        kube.replace(str(self.directory / (action + "-request")),
                     json.dumps(dict(id=asked.id, cameras=[VENDOR[view] for view in views])) + "\n")
        return asked

    def withdraw(self, action):
        (self.directory / (action + "-request")).unlink(missing_ok=True)

    def answer(self, action, asked, now):
        """The orin container's result for ``asked``: None while it is awaited, {} when it did not come in time. The
        request is taken back once answered or no longer waited for: each is done once."""
        try:
            result = json.loads((self.directory / (action + "-result")).read_text())
        except (OSError, ValueError):  # none yet, or being written
            result = {}
        if result.get("id") != asked.id:
            if now - asked.at < ANSWER_SECONDS:
                return None
            result = {}
        self.withdraw(action)
        return result

    def usb(self):
        """Each camera's USB device by the vendor's name as last found, None before the first look."""
        try:
            return json.loads((self.directory / "usb").read_text())
        except OSError:
            return None
