"""Where the cameras are on the Orin's USB, as the orin container finds them, and what of their links and plugs only a
person can mend: the recovery ladder (camera_recovery.py) goes by it."""
from camera_orin import VENDOR
from camera_reasons import HEAD_CHECKS, OFF_BUS, STOPPED, wiring_advice

MEAN_SECONDS, SHORT_FPS = 300, 20.0  # under it over this long, of 30: two driver restarts' blanks do not reach it


class Wiring:
    def __init__(self, cameras):
        self.cameras = cameras
        self.usb = {}  # each camera's USB device as last found, by the vendor's name
        self.paths = {}  # each camera's USB path as last found on the bus
        self.advice = {}  # what to do about each camera's link or plug
        self.miswired = set()  # the stuck cameras that lose frames to the head on their root port (wiring_advice)
        self.stops = 0  # how often the head's stream stopped in the last hour and was brought back

    def locate(self, usb, records):
        """The cameras as ``usb`` has them now: {view: why} of the stuck ones (by the ladder's ``records``) whose ladder
        starts over."""
        self.usb = usb
        found = {view: usb[VENDOR[view]]["path"] for view in self.cameras.views if VENDOR[view] in usb}
        helped = {}
        for view, path in found.items():
            before, reason = self.paths.get(view, path), records[view].reason
            if reason and before != path:  # rewired as its advice says: a reset keeps the port
                helped[view] = "it moved to USB %s (was %s)" % (path, before)
            elif reason in OFF_BUS:  # the Orin powered anew
                helped[view] = "it is on USB %s again" % path
        self.paths.update(found)
        self.advice = wiring_advice(found)
        for view in self.miswired - self.advice.keys():
            helped.setdefault(view, "it no longer shares the head's USB root port")
        self.stops = usb.get(VENDOR["head"], {}).get("stops", 0)
        if self.stops:
            self.advice["head"] = STOPPED % self.stops + HEAD_CHECKS
        return helped

    def find_miswired(self):
        """{view: what to do} of the wrists that lose their frames to the head on its root port."""
        if self.cameras.fps("head", MEAN_SECONDS) < SHORT_FPS:
            return {}
        # Not the head's advice: the head is not short.
        found = {view: advice for view, advice in self.advice.items()
                 if self.cameras.fps(view, MEAN_SECONDS) < SHORT_FPS}
        self.miswired = set(found)
        return found
