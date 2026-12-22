"""The restart of the robot its holding Run asks for (the Node's annotation rlark.io/robot-restart): run once per id and
holder, never under another Run's mark, a session of the device layer, a maintenance or a repair."""
import json
import re
import threading
import time

import host
import kube

RESTARTING = ("lowering", "raising")  # the phases of a restart under way
RESTART_HISTORY = 32  # the restarts started on this host, by (id, holder), that are never run again
# The device layer's mark of an attach that only reads the robot (motion not enabled), of the Run it names.
OBSERVATION = "an observation of Run %s is attached to the device layer"


def restart_refusal(holder, lease):
    """Why the restart ``holder`` asked for is not run, or "": the claim is another's, a mark is not its Run's, the
    device layer still has a session, or a maintenance holds the robot."""
    held = json.loads(host.CLAIM_FILE.read_text())["holder"] if host.CLAIM_FILE.exists() else None
    if held != holder:
        return "the robot is held by %s, not by %s" % (held or "nobody", holder)
    found = host.marks()
    if found.get(host.DEVICE_MARK) == OBSERVATION % holder:
        del found[host.DEVICE_MARK]
    if host.DEVICE_MARK in found:
        return "a session of the device layer still drives the robot (%s: %s): it is released first" % (
            host.DEVICE_MARK, found[host.DEVICE_MARK])
    of_its_run = re.compile(r"(?<![\w.-])Run %s(?![\w.-])" % re.escape(holder))
    others = ["%s: %s" % (name, why) for name, why in found.items() if not of_its_run.search(why)]
    if others:
        return "in use by others: %s" % "; ".join(others)
    return "maintenance: %s" % lease["why"] if lease and lease["kind"] else ""


class Restart:
    """The last restart a holder asked for (``now``, published on the Node; None: none yet) and the (id, holder) of
    the last RESTART_HISTORY started, kept in ``record``. One under way when this service stopped has failed."""

    def __init__(self, power, record):
        self.power, self.record = power, record
        self.now, self.started = None, []
        self.saving = threading.Lock()  # a restart's thread writes the record too
        if record.exists():
            kept = json.loads(record.read_text())
            self.now, self.started = kept["last"], [tuple(started) for started in kept["started"]]
            if self.running():
                self.now = dict(self.now, phase="failed", error="the power service restarted during it", at=time.time())

    def running(self):
        return self.now is not None and self.now["phase"] in RESTARTING

    def save(self):
        with self.saving:
            kube.replace(str(self.record), json.dumps(dict(last=self.now, started=self.started)) + "\n")

    def ask(self, request, sleep=time.sleep):
        """The restart ``request`` started on a thread of its own, unless it was started already (kept on the host
        before each runs) or one runs."""
        asked = request["id"], request["holder"]
        if self.running() or asked in self.started:
            return
        with self.power.lock:
            self.now = dict(id=request["id"], level=request["level"], holder=request["holder"], phase="lowering",
                            error="", at=time.time())
            self.started = (self.started + [asked])[-RESTART_HISTORY:]
            self.save()
        print("%s restart %s (%s) for %s" % (time.strftime("%F %T"), request["id"], request["level"], request["holder"]),
              flush=True)
        threading.Thread(target=self.run, args=(host.maintenance(), sleep), daemon=True).start()

    def phase(self, name, error=""):
        self.now = dict(self.now, phase=name, error=error, at=time.time())
        self.save()
        if error:
            print("%s restart %s failed: %s" % (time.strftime("%F %T"), self.now["id"], error), flush=True)

    def refusal(self, lease):
        """Why the restart asked for is not run, or ""."""
        refused = restart_refusal(self.now["holder"], lease)
        if refused:
            return refused
        state = self.power.state()
        if not state["monitor"]:
            return "the vendor's system monitor does not answer"
        if state["emergency_stop"]:
            return "emergency stop"
        if self.power.repairing:
            return "repair %s under way" % self.power.repairing
        return self.power.repair.driver_refusal()

    def run(self, lease, sleep):
        """The driver stopped and the arms let sink, for level power the motors off for POWER_OFF_SECONDS (lower),
        then up to ready (bring_up)."""
        refused = self.refusal(lease)
        if refused:
            return self.phase("failed", refused)
        try:
            failed = self.power.lower(self.now["level"] == "power", sleep)
            if failed:
                return self.phase("failed", failed)
            self.phase("raising")
            status, answer = self.power.bring_up(sleep)
        except Exception as error:  # the vendor's service is gone or failed
            return self.phase("failed", "vendor service failed: %s" % error)
        if status != 200:
            return self.phase("failed", answer.get("reason") or answer["detail"])
        self.phase("done")
