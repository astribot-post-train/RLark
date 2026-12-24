"""The S1U robot x86's model configuration (astribot/s1u): the node tuner, the node profile, the Orin and the
clock. Run with pytest from any directory: python3 -m pytest astribot/s1u/tests."""
import base64
import contextlib
import fcntl
import hashlib
import importlib.util
import io
import json
import os
import re
import runpy
import shlex
import subprocess
import sys
import tarfile
import threading
import struct
import time
from pathlib import Path

import pytest

HERE = Path(__file__).resolve().parents[1]
TUNER, ORIN, CLOCK = HERE / "tuner", HERE / "orin", HERE / "clock"
CATALOG = HERE.parents[1] / "apps/rlark/pkg/addons/catalog/s1u-robot"
for directory in (TUNER, ORIN, CLOCK):
    sys.path.insert(0, str(directory))  # node_tuner.py imports its modules from beside itself
specification = importlib.util.spec_from_file_location("node_tuner", TUNER / "node_tuner.py")
node_tuner = importlib.util.module_from_spec(specification)
specification.loader.exec_module(node_tuner)
import camera_switch  # noqa: E402
import clock  # noqa: E402
import link_restart  # noqa: E402
import maintenance  # noqa: E402
import node_host  # noqa: E402
import node_report  # noqa: E402
import node_spec  # noqa: E402
import ntp  # noqa: E402
import orin  # noqa: E402
import restart_request  # noqa: E402
import time_chain as vendor_chain  # noqa: E402

PROFILE = dict(line.split("=", 1) for line in (TUNER / "node_profile.env").read_text().splitlines()
               if line[:1].isalpha() and "=" in line)


def shell(function):
    """A function of node_profile.sh or its install with the profile's values, on a 20-CPU host."""
    script = (TUNER / "node_profile.sh").read_text()
    functions = script[script.index("cpus() {"):script.index('case "${1:-}" in')] + (TUNER / "node_install.sh").read_text()
    return subprocess.run(["bash", "-c", f"nproc() {{ echo 20; }}\n{functions}\nsource {TUNER}/node_profile.env\n{function}"],
                          check=True, capture_output=True, text=True).stdout.strip()


def done(stdout=b"", returncode=0, stderr=b""):
    return type("R", (), {"returncode": returncode, "stdout": stdout, "stderr": stderr})()


def test_every_cpu_no_pod_may_use_is_reserved_for_the_vendor_and_the_host():
    # Pods: the device layer's 6-9 and 10-15, the others' 16-19.
    assert shell("reserved") == "0-5"
    assert shell('ranges "3,4,5,8,9"') == "3-5,8-9"


def test_the_node_label_says_what_an_operator_or_the_tuner_must_do():
    ok = "ok     governor of every CPU: powersave\nok     isolated CPUs (kernel command line): 3-5,8-9\n"
    assert node_tuner.state(ok) == ("ok", "")
    drift = ok + "DRIFT  governor of every CPU: performance powersave (profile: powersave)\n"
    assert node_tuner.state(drift) == ("drift", "governor of every CPU: performance powersave (profile: powersave)")
    # A rule that only a restart of kubelet makes hold decides the label, whatever else drifts.
    kubelet = "KUBELET  kubelet's CPU manager: static, started before its configuration (profile: static, started with its configuration)\n"
    value, report = node_tuner.state(drift + kubelet)
    assert value == "kubelet-restart-required" and "CPU manager" in report and "governor" in report


def test_a_restart_that_did_not_happen_is_tried_again_and_one_that_did_not_help_is_not():
    # s1u-02-x86, 11-13: the restart step failed before it called the vendor's service, and was never tried again.
    restart, over = maintenance.restart, lambda why: maintenance.Attempt(over=why)
    record, why = restart("host", {}, "p1", "boot-a", 1000.0)
    assert record == dict(kind="host", profile="p1", attempts=1, was="boot-a", at=1000.0) and why == ""
    assert restart("host", record, "p1", "boot-a", 1060.0) == maintenance.Attempt()  # asked for: it may still happen
    second, _ = restart("host", dict(record, said="ROS_MASTER_URI: unbound variable"), "p1", "boot-a", 1400.0)
    assert second["attempts"] == 2 and second["at"] == 1400.0
    third, _ = restart("host", second, "p1", "boot-a", 1800.0)
    assert restart("host", third, "p1", "boot-a", 2200.0) == over(
        "3 attempts did not restart it; the last said: ROS_MASTER_URI: unbound variable")
    assert restart("host", record, "p1", "boot-b", 1400.0) == over(
        "it was restarted for this profile and the rules still do not hold")
    assert restart("host", third, "p2", "boot-a", 2200.0).record["attempts"] == 1
    assert restart("kubelet", third, "p1", "4242", 2200.0).record == dict(
        kind="kubelet", profile="p1", attempts=1, was="4242", at=2200.0)


class Tuned:
    """A robot's host and Node as its tuner meets them: what node_profile.sh says, the Node's labels and annotations
    as the tuner last published them, the clock, the boot."""

    def __init__(self, monkeypatch, tmp_path, mode="all", status="ok     everything\n"):
        self.calls, self.now, self.boot, self.directory = [], 10_000.0, "boot-a", tmp_path
        self.labels, self.annotations = {"rlark.io/node-category": "robot", maintenance.POWER_STATE: "ready"}, {}
        self.said = {("status",): status, ("facts",): "record body serial=XCSU21\nrecord body parameters=0f0f\n"
                                                    "record installed from=install-v1.36.6-1f76a58.ed2b6c05a7df\n",
                     ("reboot",): "restarting the robot for its node profile\n"}
        for name, value in (("NODE_NAME", "s1u-03-x86"), ("S1U_NODE_REBOOT", "idle"), ("S1U_NODE_ROLLOUT", mode),
                            ("S1U_NODE_POWER_OFF", "unattended"),
                            ("S1U_IMAGE", "registry/rlark/s1u-robot@sha256:1"),
                            ("S1U_DEVICE_IMAGE", "registry/fleet/robot@sha256:2")):
            monkeypatch.setenv(name, value)
        monkeypatch.setattr(node_host, "HOST", str(tmp_path))
        tmp_path.mkdir(parents=True, exist_ok=True)
        (tmp_path / "kubelet.conf").write_text("    server: https://cp.site.rlark.internal:6443\n")
        monkeypatch.setattr(node_tuner, "KUBELET_CONFIG", str(tmp_path / "kubelet.conf"))
        monkeypatch.setattr(maintenance, "LOWER_PASS_SECONDS", 0)
        monkeypatch.setattr(node_host, "host", self.host)
        monkeypatch.setattr(node_tuner.kube, "node_metadata", lambda timeout=10: dict(
            uid="node-uid", labels=dict(self.labels), annotations=dict(self.annotations)))
        monkeypatch.setattr(node_report, "publish", self.publish)
        monkeypatch.setattr(maintenance, "running", lambda kind: self.boot)
        monkeypatch.setattr(node_tuner.time, "time", lambda: self.now)

    def host(self, *arguments, quiet=False):
        self.calls.append(arguments)
        said = self.said.get(arguments, "")
        return 0, said.pop(0) if isinstance(said, list) else said

    def publish(self, value, report, labels={}, *, expected_node=None, **annotations):
        self.labels.update(labels, **{node_report.STATE: value})
        self.annotations.update(annotations, **{node_report.REPORT: report})

    def follow(self, seconds=60.0):
        self.now += seconds
        self.calls.clear()
        return node_tuner.follow("p1", "")

    def lease(self):
        return json.loads((self.directory / "maintenance").read_text())

    def maintenance(self):
        said = json.loads(self.annotations[maintenance.MAINTENANCE])
        assert self.labels[node_report.MAINTENANCE_STATE] == said.get("state", "none")
        return said.get("state", "none"), said.get("why", "")

    def restarted(self, status="ok     everything\n"):
        """The host booted again: /run is empty, the rules read anew."""
        self.boot, self.said[("status",)] = self.boot + "+", status
        (self.directory / "maintenance").unlink()


def test_a_robot_is_lowered_for_a_restart_on_request_and_one_that_does_not_happen_is_tried_three_times(tmp_path, monkeypatch):
    robot = Tuned(monkeypatch, tmp_path)
    robot.labels[restart_request.REQUEST] = "1"
    # Its lease: off for a restart of the robot. The motors are on, as every robot's are all the time: no reason to
    # wait, the power service lowers it, and the restart is asked for once it is down.
    robot.said[("up", "host")] = "its motors are powered\n"
    robot.follow()
    assert robot.maintenance() == ("lowering", "its motors are powered")
    lease = robot.lease()
    assert (lease["kind"], lease["power"], lease["held"], lease["why"]) == (
        "host", "off", True, "restarting the robot on request 1") and lease["until"] == robot.now + 600
    assert ("reboot",) not in robot.calls and maintenance.REQUESTED not in robot.annotations
    assert robot.annotations[node_report.REPORT] == "restarting the robot on request 1: lowering (its motors are powered); "
    robot.said[("up", "host")] = ""
    robot.follow()
    assert robot.calls[-1] == ("reboot",) and robot.maintenance() == ("acting", "restarting the robot on request 1")
    record = json.loads(robot.annotations[maintenance.REQUESTED])
    assert (record["attempts"], record["was"], record["said"]) == (1, "boot-a", "restarting the robot for its node profile\n")
    assert robot.labels["rlark.io/rollout-state"] == "acting" and robot.lease()["since"] == lease["since"]
    # Not restarted yet: the lease stays, nothing is asked twice within five minutes; then it is, three times in all.
    robot.follow()
    assert ("reboot",) not in robot.calls and robot.lease()["held"] and robot.maintenance()[0] == "acting"
    robot.follow(300)
    assert robot.calls[-1] == ("reboot",) and json.loads(robot.annotations[maintenance.REQUESTED])["attempts"] == 2
    # Three attempts did not restart it: failed, the lease given up, the robot back at its desired state.
    robot.follow(300)
    robot.follow(300)
    assert robot.maintenance() == ("failed", "3 attempts did not restart it; the last said: restarting the robot for its node profile\n")
    assert robot.lease()["kind"] == "" and ("reboot",) not in robot.calls
    # It restarted after all: the request is done and holds nothing.
    (tmp_path / "maintenance").write_text("{}")
    robot.restarted()
    robot.follow()
    assert robot.maintenance() == ("none", "") and robot.lease()["kind"] == "" and robot.calls[-1] != ("reboot",)
    assert "done" in json.loads(robot.annotations[maintenance.REQUESTED])


def test_a_maintenance_waits_for_no_run_and_only_for_the_robots_own_conditions(tmp_path, monkeypatch):
    robot = Tuned(monkeypatch, tmp_path)
    robot.labels[restart_request.REQUEST] = "2"
    # A Station serves a Run: no reason to wait, the lease is held at once and the power service takes the robot
    # from the Run.
    robot.said[("up", "host")] = "astribot_driver runs\n"
    robot.follow()
    assert robot.maintenance() == ("lowering", "astribot_driver runs") and robot.lease()["held"]
    (tmp_path / "maintenance").write_text("{}")  # let go, for the conditions below
    # The emergency stop pressed, the hardware in error: nothing is begun, and a robot that is not up is not
    # brought up only to be lowered again for the restart.
    robot.labels[maintenance.POWER_STATE] = "estop"
    robot.follow()
    assert robot.maintenance() == ("waiting", "the robot is in estop") and robot.lease()["held"] is False
    robot.labels[maintenance.POWER_STATE] = "ready"
    robot.follow()
    robot.follow()
    assert robot.maintenance() == ("lowering", "astribot_driver runs") and robot.lease()["held"]
    # A robot that does not come down: failed, the lease given up (its power service brings it back). The person who
    # asked was told so: it is not begun again, however long the label stays.
    robot.follow(300)
    assert robot.maintenance() == ("failed", "the robot did not come down within 300 s: astribot_driver runs")
    assert robot.lease()["kind"] == "" and ("reboot",) not in robot.calls
    assert json.loads(robot.annotations[maintenance.REQUESTED]) == dict(
        profile="2", failed="the robot did not come down within 300 s: astribot_driver runs")
    robot.said[("up", "host")] = ""
    robot.follow(3600)
    assert robot.maintenance() == ("none", "") and robot.lease()["kind"] == "" and ("reboot",) not in robot.calls
    robot.labels[restart_request.REQUEST] = "3"
    robot.follow()
    assert robot.calls[-1] == ("reboot",) and json.loads(robot.annotations[maintenance.REQUESTED])["profile"] == "3"


def test_kubelets_restart_stops_the_driver_only_and_a_persons_request_is_a_maintenance_too(tmp_path, monkeypatch):
    robot = Tuned(monkeypatch, tmp_path, status="KUBELET kubelet's CPU manager: static, started before its configuration\n")
    robot.follow()
    assert robot.lease()["power"] == "powered" and robot.calls[-1] == ("restart-kubelet",)
    assert json.loads(robot.annotations[maintenance.RESTART])["kind"] == "kubelet"
    robot.boot, robot.said[("status",)] = "4242", "ok     everything\n"
    robot.follow()
    assert robot.maintenance() == ("none", "") and robot.lease()["kind"] == ""
    # A restart on request (label): refused while the profile does not hold; else lowered and restarted like any
    # other, once, and after the boot it says done.
    robot.labels[restart_request.REQUEST] = "7"
    robot.said[("status",)] = "DRIFT  governor of every CPU: performance (profile: powersave)\n"
    robot.follow()
    assert robot.annotations[node_report.REPORT].startswith("restart request 7 refused, the node profile does not hold")
    assert robot.lease()["kind"] == ""
    # The refused request keeps no payload from switching.
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(payloads={"quest-bridge": dict(wanted="56ca", running="1f00")}))
    robot.follow()
    assert robot.lease()["why"] == "switching the Orin to quest-bridge 56ca"
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(payloads={"quest-bridge": dict(wanted="56ca", running="56ca")}))
    # The profile holds again: the refused request is over, only a new one restarts the robot.
    robot.said[("status",)] = "ok     everything\n"
    robot.follow()
    assert ("reboot",) not in robot.calls and robot.lease()["kind"] == ""
    asked = json.loads(robot.annotations[maintenance.REQUESTED])
    assert asked["profile"] == "7" and "governor of every CPU" in asked["failed"]
    robot.labels[restart_request.REQUEST] = "8"
    robot.follow()
    assert robot.calls[-1] == ("reboot",) and robot.lease()["why"] == "restarting the robot on request 8"
    asked = json.loads(robot.annotations[maintenance.REQUESTED])
    assert (asked["profile"], asked["attempts"], asked["was"]) == ("8", 1, "4242")
    robot.restarted()
    robot.follow()
    robot.follow()
    asked = json.loads(robot.annotations[maintenance.REQUESTED])
    assert asked["done"].endswith("Z") and asked["attempts"] == 1 and ("reboot",) not in robot.calls
    assert robot.maintenance() == ("none", "")
    # Where kubelet alone needs a restart and the robot restarts nothing by itself, a request restarts kubelet only.
    monkeypatch.setenv("S1U_NODE_REBOOT", "never")
    robot.said[("status",)] = "KUBELET kubelet's CPU manager: static, started before its configuration\n"
    robot.labels[restart_request.REQUEST] = "9"
    robot.follow()
    assert robot.calls[-1] == ("restart-kubelet",) and robot.lease()["why"] == "restarting kubelet on request 9"
    assert json.loads(robot.annotations[maintenance.REQUESTED])["kind"] == "kubelet"
    robot.boot, robot.said[("status",)] = "kubelet-b", "ok     everything\n"
    robot.follow()
    assert "done" in json.loads(robot.annotations[maintenance.REQUESTED]) and robot.maintenance() == ("none", "")
    assert ("restart-kubelet",) not in robot.calls and ("reboot",) not in robot.calls
    # The done request's label stays on the Node and keeps no payload from switching.
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(payloads={"quest-bridge": dict(wanted="56ca", running="1f00")}))
    robot.follow()
    assert robot.lease()["why"] == "switching the Orin to quest-bridge 56ca" and robot.maintenance()[0] == "acting"


def test_a_restart_a_person_asks_for_is_seen_at_once_and_waits_for_no_other_robot(tmp_path, monkeypatch):
    robot = Tuned(monkeypatch, tmp_path, mode="paused")
    robot.labels[restart_request.REQUEST] = "8"
    robot.follow()
    assert robot.calls[-1] == ("reboot",)
    # The Node's watch tells it: each new request once, and a Node without one is none.
    told, requested = [], threading.Event()

    def events(values):
        for value in values:
            yield json.dumps(dict(type="MODIFIED", object=dict(metadata=dict(labels={restart_request.REQUEST: value} if value else {})))).encode()
            told.append(requested.is_set())
            requested.clear()

    watches = iter([events(["7", "7", "8", "8", "9"]), OSError("away"), events(["9", None])])

    def request(method, path, timeout):
        assert "watch=true&fieldSelector=metadata.name%3Ds1u-03-x86" in path and timeout == 35
        reply = next(watches)
        if isinstance(reply, OSError):
            raise reply
        return contextlib.nullcontext(reply)

    monkeypatch.setattr(node_tuner.kube, "request", request)
    monkeypatch.setattr(node_tuner.kube.time, "sleep", lambda seconds: None)
    with pytest.raises(RuntimeError):
        node_tuner.watch(requested)
    assert told == [False, False, True, False, True, False, False]


def test_the_orins_payload_is_switched_under_the_tuners_lease(tmp_path, monkeypatch):
    robot = Tuned(monkeypatch, tmp_path, status="ok     everything\n")
    robot.labels[node_spec.ORIN] = "updating"
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(payloads={
        "quest-bridge": dict(wanted="56ca", running="1f00"), "lights": dict(wanted="aa", running="aa")}))
    # A session on the robot is no reason to wait: the lease lowers nothing and keeps new sessions off while the
    # Orin's container switches.
    robot.follow()
    lease = robot.lease()
    assert (lease["kind"], lease["power"], lease["held"], lease["why"]) == (
        "payload", "ready", True, "switching the Orin to quest-bridge 56ca")
    assert (tmp_path / "rollout").read_text() == "allowed\n" and robot.maintenance()[0] == "acting"
    assert ("up", "host") not in robot.calls and ("reboot",) not in robot.calls
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(payloads={"quest-bridge": dict(wanted="56ca", running="56ca")}))
    robot.labels[node_spec.ORIN] = "ok"
    robot.follow()
    assert robot.maintenance() == ("none", "") and robot.lease()["kind"] == ""
    assert (tmp_path / "rollout").read_text().startswith("waiting: ") and robot.labels["rlark.io/rollout-state"] == "done"
    # A payload the Orin does not switch to within ten minutes: failed, the lease given up.
    # An Orin out of MAXN takes the same lease: the switch may reboot it.
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(power_mode="0002", payloads={}))
    robot.follow()
    assert robot.lease()["why"] == "switching the Orin to the MAXN power mode" and robot.maintenance()[0] == "acting"
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(power_mode="0000", payloads={}))
    robot.follow()
    assert robot.maintenance() == ("none", "") and robot.lease()["kind"] == ""
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(payloads={"quest-bridge": dict(wanted="77", running="56ca")}))
    robot.follow()
    robot.follow(601)
    assert robot.maintenance() == ("failed", "the Orin did not switch within 600 s") and robot.lease()["kind"] == ""


def test_a_restart_waits_for_the_drivers_stop(tmp_path):
    script = (TUNER / "node_profile.sh").read_text()
    library = script.rsplit('case "${1:-}" in', 1)[0].replace(
        "PROFILE=/etc/rlark/s1u/node_profile.env", "PROFILE=%s" % (TUNER / "node_profile.env"))
    (tmp_path / "library.sh").write_text(library)

    def said(command, driver="false"):
        return subprocess.run(["bash", "-c", "source %s; driver_runs() { %s; }; %s" % (
            tmp_path / "library.sh", driver, command)], capture_output=True, text=True).stdout.strip()

    assert said("up kubelet", driver="true") == "astribot_driver runs" and said("up kubelet") == ""
    # A restart that fails says why: up silences its own commands, not those of the caller.
    assert said("exec 2>&1; up kubelet || echo refused >&2") == "refused"


def test_a_node_conforms_when_every_item_of_the_specification_holds_and_like_nodes_have_one_fingerprint():
    text = ("model os=ubuntu 20.04\nmodel kernel=5.15.0-139-generic\nmodel container runtime version=1.7.24\n"
            "model registry credentials on the node=none\nmodel kubelet arguments=--config=/var/lib/kubelet/config.yaml\n"
            "site name servers=192.168.31.1\nbody grippers=left v1 right v1\nrecord body serial=XC%s\nrecord firmware=B%s\n"
            "record installed from=install-v1.36.6-1f76a58.ed2b6c05a7df\n")
    labels = {"rlark.io/robot-model": "s1u", "rlark.io/robot-id": "s1u-02", "rlark.io/node-category": "robot",
              "rlark.io/robot-body": "s1u", node_spec.ORIN: "ok", node_spec.CLOCK: "no_source"}
    failing, marks = node_spec.conformance(node_spec.parse(text % (2, 2)), labels, {}, "ok", "")
    assert failing == ["%s (%s): not declared on the Node" % reference[:2] for reference in node_spec.REFERENCES]
    declared = {"rlark.io/node-install-spec": "v1.33.13-abc.0123456789ab", "rlark.io/node-install-state": "ok",
                "rlark.io/registry-trust.spec": "ab12", "rlark.io/registry-trust.state": "deferred ab12: config_path"}
    check = lambda: node_spec.conformance(node_spec.parse(text % (2, 2)), labels, declared, "ok", "")
    assert check()[0] == ["registry trust (registry-trust): deferred ab12: config_path"]
    # Every item has a mechanism in this repository that declares it: one nobody writes would keep every robot not-ok.
    assert [owner for _, owner, _, _ in node_spec.REFERENCES] == ["installer", "registry-trust"]
    declared["rlark.io/registry-trust.state"] = "applied ab12"
    conforming, trusted = check()
    assert conforming == [] and trusted[node_spec.FINGERPRINT + "model"] != marks[node_spec.FINGERPRINT + "model"]
    other = dict(labels, **{"rlark.io/robot-id": "s1u-01", "rlark.io/robot-body": "s1u_observer"})
    _, others = node_spec.conformance(node_spec.parse(text % (1, 1)), other, {}, "ok", "")
    model, site, body = (node_spec.FINGERPRINT + scope for scope in ("model", "site", "body"))
    assert marks[model] == others[model] and marks[site] == others[site] and marks[body] != others[body]
    drift = text.replace("5.15.0-139", "5.15.0-140").replace("node=none", "node=present") % (2, 2)
    labels.update({"rlark.io/robot-id": "s1u-07", node_spec.ORIN: "unreachable"})
    del labels["rlark.io/robot-body"]
    failing, changed = node_spec.conformance(node_spec.parse(drift), labels, {}, "kubelet-restart-required", "10.254.240.1")
    assert changed[model] != marks[model] and changed[site] == marks[site]
    assert failing[:4] == [
        "node profile (node-profile): kubelet-restart-required",
        "kernel (vendor): 5.15.0-140-generic, specified 5.15.0-139-generic",
        "registry credentials on the node (registry-trust): present, specified none",
        "label rlark.io/robot-body (admission): missing"]
    assert failing[-2:] == ["Orin (orin): unreachable", "clock (clock): no_source"]


def test_nothing_is_installed_on_a_node_that_is_not_a_robot(tmp_path, monkeypatch):
    calls = []
    monkeypatch.setattr(node_host, "HOST", str(tmp_path))
    (tmp_path / "kubelet.conf").write_text("    server: https://cp.site.rlark.internal:6443\n")
    monkeypatch.setattr(node_tuner, "KUBELET_CONFIG", str(tmp_path / "kubelet.conf"))
    monkeypatch.setenv("NODE_NAME", "alexfu")
    monkeypatch.setattr(node_tuner.shutil, "copy", lambda *paths: None)
    monkeypatch.setattr(node_host, "host", lambda *arguments, quiet=False: calls.append(arguments) or (0, ""))
    monkeypatch.setattr(node_tuner.kube, "node_metadata", lambda timeout=10: dict(labels={"rlark.io/cluster-id": "rlark-robot-s1u-01"}))

    class Stop(Exception):
        pass

    def stop(seconds):
        raise Stop

    monkeypatch.setattr(node_tuner.time, "sleep", stop)
    with pytest.raises(Stop):
        node_tuner.main()
    assert calls == []  # the control plane of the robot cluster is a workstation: its host is not touched


def test_paused_holds_the_tuners_own_maintenance_and_the_rollout_says_where_the_robot_is(tmp_path, monkeypatch):
    image = "registry/rlark/s1u-robot@sha256:2"
    tuned = Tuned(monkeypatch, tmp_path, mode="paused",
                  status="KUBELET kubelet's CPU manager: static, started before its configuration\n")
    monkeypatch.setenv("S1U_IMAGE", image)
    tuned.follow(0)
    assert ("restart-kubelet",) not in tuned.calls and tuned.labels["rlark.io/rollout-state"] == "paused"
    assert tuned.maintenance() == ("waiting", "the Addon's parameter rollout is paused")
    assert json.loads(tuned.annotations["rlark.io/rollout"])["why"] == "the Addon's parameter rollout is paused"
    monkeypatch.setenv("S1U_NODE_ROLLOUT", "all")
    tuned.follow(0)
    assert tuned.calls[-1] == ("restart-kubelet",) and tuned.labels["rlark.io/rollout-state"] == "acting"
    # Done: the profile holds and the Orin is as the Addon declares.
    tuned.said[("status",)] = "ok     everything\n"
    tuned.labels[node_spec.ORIN] = "ok"
    tuned.follow(0)
    assert tuned.labels["rlark.io/rollout-state"] == "done"
    assert json.loads(tuned.annotations["rlark.io/rollout"]) == dict(change=image, state="done", why="", since=tuned.now)
    assert json.loads(tuned.annotations["rlark.io/images"]) == dict(robot=image, device="registry/fleet/robot@sha256:2")


def test_a_host_without_frequency_scaling_gets_the_rest_of_what_apply_sets(tmp_path):
    """Staging, 11-16: on a machine without cpufreq apply ended at the governor, every pass, before the default route
    and the scheduler's tunables."""
    script = (TUNER / "node_profile.sh").read_text()
    governors = "  local governor\n  # A host without" + script.split("  # A host without", 1)[1].split("  # The ports the robot's own", 1)[0].replace(
        "/sys/devices/system/cpu", str(tmp_path))
    run = "set -Eeuo pipefail; S1U_CPU_GOVERNOR=powersave\napply() {\n%s\n}\napply\necho reached" % governors
    assert subprocess.run(["bash", "-c", run], capture_output=True, text=True).stdout == "reached\n"
    (tmp_path / "cpu0/cpufreq").mkdir(parents=True)
    (tmp_path / "cpu0/cpufreq/scaling_governor").write_text("performance\n")
    assert subprocess.run(["bash", "-c", run], capture_output=True, text=True).stdout == "reached\n"
    assert (tmp_path / "cpu0/cpufreq/scaling_governor").read_text() == "powersave\n"


def test_the_x86_holds_its_own_address_only_and_everything_else_leaves_through_the_orin(tmp_path):
    """s1u_02 11-13: its Orin was leased the address of the site's network the x86 held by hand, and the x86 was gone.
    The x86 holds its own address, the Orin forwards under whatever address it has."""
    script = (TUNER / "node_profile.sh").read_text().replace(
        "/etc/rlark/s1u/node_profile.env", str(TUNER / "node_profile.env")).replace(
        "STATE=/run/rlark/s1u", "STATE=%s" % tmp_path)
    (tmp_path / "library.sh").write_text(script.rsplit('case "${1:-}" in', 1)[0] + (TUNER / "node_status.sh").read_text())
    (tmp_path / "ip").write_text("""#!/bin/bash
case "$*" in
  "-4 -o addr show to 192.168.0.10") echo "2: enp2s0    inet 192.168.0.10/24 brd 192.168.0.255 scope global enp2s0" ;;
  "-4 -o addr show dev enp2s0") echo "2: enp2s0    inet 192.168.0.10/24 brd 192.168.0.255 scope global enp2s0"
     [[ ! -f $STUB/second ]] || echo "2: enp2s0    inet 192.168.31.250/32 scope global enp2s0" ;;
  "-4 route show default"*) [[ ! -f $STUB/routed ]] || echo "default via 192.168.0.11 dev enp2s0 proto static metric 100" ;;
  "route replace default via 192.168.0.11 dev enp2s0 proto static metric 100") touch $STUB/routed ;;
  "addr del 192.168.31.250/32 dev enp2s0") rm $STUB/second; echo "ip $*" >> $STUB/calls ;;
  "route del "*) echo "ip $*" >> $STUB/calls ;;
esac
""")
    (tmp_path / "nmcli").write_text("""#!/bin/bash
case "$*" in
  "-g GENERAL.CONNECTION device show enp2s0") echo "Wired connection 3" ;;
  "-g ipv4.addresses,ipv4.routes connection show Wired connection 3")
     if [[ -f $STUB/stale ]]; then printf '192.168.0.10/24, 192.168.31.250/32\n%s\n' "$(cat $STUB/stale)"; else echo 192.168.0.10/24; echo; fi ;;
  "-g ipv4.routes connection show Wired connection 3") cat $STUB/stale ;;
  "connection modify Wired connection 3 ipv4.addresses 192.168.0.10/24 ipv4.routes ") rm $STUB/stale; echo "nmcli $*" >> $STUB/calls ;;
  *) echo "nmcli $*" >> $STUB/calls ;;
esac
""")
    (tmp_path / "ping").write_text("#!/bin/bash\n[[ -f $STUB/masquerade && $* == *' registry.rlark.internal' ]]\n")
    (tmp_path / "hostname").write_text("#!/bin/sh\necho 192.168.0.10 192.168.31.251 10.254.240.7\n")
    (tmp_path / "tc").write_text("""#!/bin/bash
case "$*" in
  "qdisc show dev enp2s0") if [[ -f $STUB/fq ]]; then printf 'qdisc mq 0: root\\nqdisc fq_codel 0: parent :1\\nqdisc fq_codel 0: parent :2\\n'
     else echo "qdisc pfifo_fast 0: root"; fi ;;
  "qdisc replace dev enp2s0 root fq_codel") touch $STUB/fq; echo "tc $*" >> $STUB/calls ;;
esac
""")
    for name in ("ip", "nmcli", "ping", "hostname", "tc"):
        (tmp_path / name).chmod(0o755)
    environment = {"PATH": "%s:/usr/bin:/bin" % tmp_path, "STUB": str(tmp_path)}
    def drift(addresses):
        (tmp_path / "orin_addresses").write_text(addresses + "\n")
        return subprocess.run(["bash", "-c", 'source %s; source $PROFILE; rule() { [[ $2 == "$3" ]] || echo "$1: $2"; }\n'
                                             "status_network; status_orin_addresses" % (tmp_path / "library.sh")],
                              capture_output=True, text=True, env=environment).stdout.splitlines()

    assert drift("192.168.31.5") == ["queueing of enp2s0's transmit queues: pfifo_fast", "default route: ",
                                     "the site's registry answers this host (registry.rlark.internal): no"]
    network = "source %s; source $PROFILE; network" % (tmp_path / "library.sh")
    for _ in range(2):
        subprocess.run(["bash", "-c", network], check=True, env=environment)
    assert (tmp_path / "calls").read_text() == ("nmcli connection modify Wired connection 3 ipv4.gateway 192.168.0.11\n"
                                                "tc qdisc replace dev enp2s0 root fq_codel\n")
    (tmp_path / "masquerade").touch()
    assert drift("192.168.31.5") == []
    # What an earlier site left: an address and routes from it in the connection, and on the running host. Reported,
    # and taken off both by apply, RLark's own routes on the interface left alone; a second pass changes nothing.
    (tmp_path / "second").touch()
    (tmp_path / "stale").write_text("198.19.0.0/24 192.168.0.11 0 src=192.168.31.250, 10.11.0.0/16 192.168.0.11\n")
    assert drift("192.168.31.5") == [
        "addresses on the robot's interface enp2s0: 192.168.0.10 192.168.31.250",
        "what the connection of enp2s0 keeps for the next boot (addresses, routes): 192.168.0.10/24, 192.168.31.250/32 "
        "198.19.0.0/24 192.168.0.11 0 src=192.168.31.250, 10.11.0.0/16 192.168.0.11"]
    (tmp_path / "calls").unlink()
    said = [subprocess.run(["bash", "-c", network], check=True, env=environment, capture_output=True, text=True).stdout
            for _ in range(2)]
    assert (tmp_path / "calls").read_text().splitlines() == [
        "ip route del 198.19.0.0/24 via 192.168.0.11 dev enp2s0 proto static",
        "ip route del 10.11.0.0/16 via 192.168.0.11 dev enp2s0 proto static",
        "nmcli connection modify Wired connection 3 ipv4.addresses 192.168.0.10/24 ipv4.routes ",
        "ip addr del 192.168.31.250/32 dev enp2s0"]
    assert said[0].splitlines()[-1] == "address 192.168.31.250/32 taken off enp2s0" and said[1] == ""
    assert drift("192.168.31.5") == []
    # Room on the disk: each filesystem of kubelet's state, said before kubelet acts on it.
    (tmp_path / "df").write_text("""#!/bin/bash
[[ "$*" == "--output=target,pcent /var/lib /var/lib/kubelet" ]] || exit 2
printf 'Mounted on Use%%\\n/ %s%%\\n/ %s%%\\n' "$(cat $STUB/used)" "$(cat $STUB/used)"
""")
    (tmp_path / "df").chmod(0o755)

    def room(used):
        (tmp_path / "used").write_text(str(used))
        return subprocess.run(["bash", "-c", "source %s; source $PROFILE; status_disk" % (tmp_path / "library.sh")],
                              capture_output=True, text=True, env=environment).stdout.splitlines()

    assert room(60) == ["ok     free space on /: 40 %"]
    assert room(81) == ["DRIFT  free space on /: 19 % (profile: at least 20 %)"]
    assert drift("192.168.31.251") == ["addresses of the Orin's uplink that this host holds too: 192.168.31.251"]
    assert drift("192.168.0.57 10.9.9.9") == [
        "addresses of the Orin's uplink inside the robot's own network 192.168.0.0/24: 192.168.0.57"]


def test_the_profile_is_installed_whole_and_taken_back_whole(tmp_path):
    """Everything install writes is gone after uninstall, backed up, on a robot no earlier version changed the boot of."""
    root = tmp_path / "root"
    script = (TUNER / "node_profile.sh").read_text().rsplit('case "${1:-}" in', 1)[0] + (TUNER / "node_install.sh").read_text()
    for path in ("/etc/", "/usr/local/", "/run/", "/var/"):
        script = script.replace(path, "%s%s" % (root, path))
    (tmp_path / "library.sh").write_text(script.replace('HERE=$(dirname "$(realpath "${BASH_SOURCE[0]}")")', "HERE=%s" % TUNER))
    for name, body in (("systemctl", 'echo "$*" >> %s/calls' % tmp_path), ("update-grub", "exit 1")):
        (tmp_path / name).write_text("#!/bin/sh\n%s\n" % body)
        (tmp_path / name).chmod(0o755)

    def run(command):
        return subprocess.run(["bash", "-c", "source %s; kubernetes_units() { echo kubelet containerd-fleet; }; place_operator_keys() { :; }; %s" % (
            tmp_path / "library.sh", command)], capture_output=True, text=True, env={"PATH": "%s:/usr/bin:/bin" % tmp_path})

    installed = run("install_profile")
    assert installed.returncode == 0, installed.stderr
    files = sorted(str(path.relative_to(root)) for path in root.rglob("*") if path.is_file())
    assert files == [
        "etc/kubernetes/kubelet.conf.d/50-rlark-s1u.conf", "etc/rlark/s1u/bodies.json", "etc/rlark/s1u/node_profile.env",
        "etc/systemd/system/containerd-fleet.service.d/rlark-s1u-cpu.conf",
        "etc/systemd/system/kubelet.service.d/rlark-s1u-cpu.conf", "etc/systemd/system/rlark-s1u-boot-report.service",
        "etc/systemd/system/rlark-s1u-profile.service", "usr/local/lib/rlark-s1u/node_facts.sh",
        "usr/local/lib/rlark-s1u/node_status.sh", "usr/local/sbin/rlark-s1u-boot-report",
        "usr/local/sbin/rlark-s1u-host-cpus", "usr/local/sbin/rlark-s1u-profile"]
    assert installed.stdout.startswith("installed: ") and len(installed.stdout.splitlines()) == len(files)
    assert run("install_profile").stdout == ""  # as it is: nothing is written
    # The static policy's state: kubelet starts without it once, by a drop-in that removes itself.
    (root / "var/lib/kubelet").mkdir(parents=True)
    (root / "var/lib/kubelet/cpu_manager_state").write_text('{"policyName":"static"}')
    (tmp_path / "calls").unlink()
    removed = run("uninstall_profile")
    assert removed.returncode == 0, removed.stderr
    left = sorted(str(path.relative_to(root)) for path in root.rglob("*") if path.is_file() and "backups" not in path.parts)
    assert left == ["etc/systemd/system/kubelet.service.d/rlark-s1u-cpu.conf", "var/lib/kubelet/cpu_manager_state"]
    assert len([path for path in (root / "var/backups").rglob("*") if path.is_file()]) == len(files)
    assert (tmp_path / "calls").read_text().splitlines()[-1] == "daemon-reload"


def test_a_registry_credential_is_a_value_not_the_empty_section_containerd_keeps_for_it(tmp_path):
    """11-14: both robots' containerd configuration has an empty [plugins."io.containerd.grpc.v1.cri".registry.auths]
    header; the node specification read it as a credential and both nodes did not conform."""
    config = tmp_path / "config.toml"

    def read(text):
        config.write_text(text)
        return subprocess.run(["bash", "-c", 'source "$0"; registry_credentials "$1" "$2"', str(TUNER / "node_facts.sh"),
                               str(config), str(tmp_path / "config.json")], capture_output=True, text=True).stdout.strip()

    assert read('[plugins."io.containerd.grpc.v1.cri".registry]\n  [plugins."io.containerd.grpc.v1.cri".registry.auths]\n') == "none"
    assert read('[plugins."io.containerd.grpc.v1.cri".registry.configs."r:5443".auth]\n  username = "u"\n') == "present"
    (tmp_path / "config.json").write_text("{}")  # kubelet's own
    assert read("") == "present"


def test_the_clock_servo_closes_a_second_within_its_rate_limit_and_only_while_the_site_answers():
    import struct

    assert clock.ctypes.sizeof(clock.Timex) == 208  # struct timex on x86-64

    def stamp(seconds):
        return int(seconds) + ntp.NTP_EPOCH, int(seconds % 1 * 2 ** 32)
    sent = 1000.0
    reply = struct.pack("!12I", *[0] * 8, *stamp(sent + 0.010 + 0.25), *stamp(sent + 0.012 + 0.25))
    offset, round_trip = ntp.offset_of(reply, sent, sent + 0.022)
    assert abs(offset + 0.25) < 1e-6 and abs(round_trip - 0.020) < 1e-6
    servo, offset, history = clock.Servo(), -1.0, []
    for _ in range(600):
        ppm = servo.frequency(offset)
        assert abs(ppm) <= clock.LIMIT_PPM
        offset += ppm * 1e-6 * clock.PERIOD_SECONDS
        history.append(offset)
    within = next(index for index, value in enumerate(history) if abs(value) <= 0.05)
    assert 25 * 60 < within * clock.PERIOD_SECONDS < 40 * 60 and max(history) < 0.05
    assert abs(history[-1]) < 1e-4
    assert vendor_chain.hardware_clock([["bash"], ["sudo", "-S", "phc2sys", "-s", "nonexistent0", "-c", "CLOCK_REALTIME"]]) is None


class TimeChain:
    """A robot's processes as clock.py reads them (/proc), its files and what main does to them, one pass at a time."""

    def __init__(self, tmp_path, monkeypatch):
        self.proc, self.adjusted, self.published, self.killed, self.offset = tmp_path / "proc", [], [], [], 0.0005
        self.round_trip = 0.0004
        (tmp_path / "in-use").mkdir()
        self.host, self.monkeypatch = tmp_path, monkeypatch
        (tmp_path / "profile").write_text("S1U_KUBERNETES_CPUS=0\nS1U_VENDOR_DRIVER=astribot_driver\nS1U_ROS_IP_ADDRESS=192.168.0.10\n")
        self.served = []
        monkeypatch.setattr(ntp, "serve", self.served.append)  # NTP for the Orin, on its own thread
        for name, value in dict(S1U_NODE_PROFILE=str(tmp_path / "profile"), S1U_SITE_TIME_SOURCE="10.254.240.1",
                                NODE_NAME="s1u-01-x86", S1U_NODE_WANTED="installed").items():
            monkeypatch.setenv(name, value)
        for name, value in dict(VENDOR=str(tmp_path / "in-use" / "vendor"), SERVO=str(tmp_path / "clock-servo.json")).items():
            monkeypatch.setattr(clock, name, value)
        for name, value in dict(PROC=str(self.proc), REPAIRED=str(tmp_path / "clock-repair.json"), ENDED_SECONDS=0).items():
            monkeypatch.setattr(vendor_chain, name, value)
        monkeypatch.setattr(vendor_chain, "hardware_clock", lambda commands: "/dev/ptp0")
        monkeypatch.setattr(ntp, "measure", lambda source: (self.offset, self.round_trip))
        monkeypatch.setattr(clock, "adjust", lambda device, ppm=None, step=None: self.adjusted.append((device, ppm, step)))
        monkeypatch.setattr(clock, "publish", lambda label, report=None: self.published.append((label, report)))
        monkeypatch.setattr(clock.os, "sched_setaffinity", lambda *_: None)
        monkeypatch.setattr(clock.os, "kill", self.kill)
        replace = os.replace  # the learned rate is kept for real, the host's report only as written
        monkeypatch.setattr(clock.os, "replace", lambda new, path: None if path.startswith("/host/") else replace(new, path))
        monkeypatch.setattr(clock.signal, "signal", lambda *_: None)
        for module in (clock, clock.kube):
            monkeypatch.setattr(module, "open", lambda path, *rest: open(
                tmp_path / os.path.basename(path) if str(path).startswith("/host/") else path, *rest), raising=False)

    def run(self, pid, command, start=0, stdout="/dev/pts/3", parent=1, opened=()):
        directory = self.proc / str(pid)
        (directory / "fd").mkdir(parents=True)
        (directory / "cmdline").write_text("".join(part + "\0" for part in command))
        (directory / "stat").write_text("%d (a b) S %d %s %d 0" % (pid, parent, " ".join(["0"] * 17), start))
        for number, target in enumerate((stdout, *opened), 1):
            (directory / "fd" / str(number)).symlink_to(target)

    def vendor(self, pid, start, interface="enp2s0", stdout="/dev/pts/3"):
        """One run of the vendor's start script: its ptp4l (pid), its phc2sys four seconds later (pid + 1), their sudos."""
        ptp4l = ["ptp4l", "-i", interface, "-m", "-H", "-S", "1.0"]
        phc2sys = ["/usr/sbin/phc2sys", "-s", interface, "-c", "CLOCK_REALTIME", "-w", "-m", "-S", "1.0"]
        self.run(pid, ptp4l, start, stdout)
        self.run(pid + 1, phc2sys, start + 400, stdout)
        self.run(pid + 2, ["sudo", "-S", *ptp4l], start, stdout)
        self.run(pid + 3, ["sudo", "-S", *phc2sys], start + 400, stdout)

    def end(self, pid):
        for path in sorted((self.proc / str(pid)).rglob("*"), reverse=True):
            path.rmdir() if path.is_dir() and not path.is_symlink() else path.unlink()
        (self.proc / str(pid)).rmdir()

    def kill(self, pid, number):
        assert number == clock.signal.SIGTERM
        self.killed.append(pid)
        self.end(pid)

    def step(self):
        """One pass of main: (label, report) as published."""
        def stop(seconds):
            raise KeyboardInterrupt
        self.published.clear(), self.adjusted.clear(), self.killed.clear()
        self.monkeypatch.setattr(clock.time, "sleep", stop)
        with pytest.raises(KeyboardInterrupt):
            clock.main()
        (published,) = self.published
        assert json.loads((self.host / "clock.json.new").read_text()) == published[1]
        return published


@pytest.fixture
def time_chain(tmp_path, monkeypatch):
    return TimeChain(tmp_path, monkeypatch)


def test_a_clock_one_phc2sys_sets_is_locked_and_nothing_is_signalled(time_chain):
    time_chain.vendor(100, 1000)
    # The other way round (the NIC follows the system clock), and a ptp4l alone on another interface.
    time_chain.run(300, ["phc2sys", "-s", "CLOCK_REALTIME", "-c", "enp2s0"])
    time_chain.run(301, ["ptp4l", "-i", "enp5s0"])
    time_chain.run(302, [])
    label, report = time_chain.step()
    assert label == "locked" and report["offset_ms"] == 0.5 and time_chain.adjusted[0][1] < 0 and not time_chain.killed


@pytest.mark.parametrize("use", ["driver", "vendor"])
def test_a_contested_clock_is_neither_stepped_nor_steered_and_a_robot_in_use_is_not_repaired(time_chain, use):
    time_chain.vendor(100, 1000)
    time_chain.vendor(200, 1100)
    if use == "driver":
        time_chain.run(300, ["/opt/astribot_driver"])
    if use == "vendor":  # its vendor holds it
        (time_chain.host / "in-use" / "vendor").write_text("")
    time_chain.offset = 5.0
    label, report = time_chain.step()
    assert label == "contested" and (report["contested"], report["surplus"]) == (2, 2) and "offset_ms" not in report
    assert time_chain.adjusted == [("/dev/ptp0", 0.0, None)] and not time_chain.killed


def test_an_idle_robots_surplus_copies_end_and_the_newest_pair_stays(time_chain, capsys):
    time_chain.vendor(100, 1000)
    time_chain.vendor(200, 1100)
    for pid, start in ((300, 1), (310, 2)):  # another interface's ptp4l, twice: not what sets the system clock
        time_chain.run(pid, ["ptp4l", "-i", "enp5s0"], start)
    label, report = time_chain.step()
    assert label == "contested" and report["surplus"] == 0 and time_chain.killed == [101, 100]
    said = capsys.readouterr().out
    assert "ending {'pid': 101" in said and "'start': 1400, 'parent': 1, 'stdout': '/dev/pts/3'" in said
    assert "Time chain after: {'pid': 201" in said
    # Measured again, and steered from 0.
    label, report = time_chain.step()
    assert label == "locked" and report["frequency_ppm"] == round(clock.Servo().frequency(time_chain.offset), 2) and not time_chain.killed
    # Twice again: one repair a boot, and no driver is to be stopped for it.
    time_chain.vendor(400, 2000)
    label, report = time_chain.step()
    assert label == "contested" and report["surplus"] == 0 and not time_chain.killed
    assert "contested again after this boot's repair" in capsys.readouterr().out
    os.remove(vendor_chain.REPAIRED)  # the next boot
    time_chain.step()
    assert time_chain.killed == [201, 200]


@pytest.mark.parametrize("held, killed", [
    (["pipe:[7]"], [201, 200]),  # the older run's output is what ptp_monitor reads
    (["pipe:[7]", "pipe:[8]"], [101, 100]),  # it cannot be told
    (["/dev/pts/3"], [101, 100]),
])
def test_the_copies_whose_output_the_vendors_monitor_reads_stay(time_chain, held, killed):
    time_chain.vendor(100, 1000, stdout="pipe:[7]")
    time_chain.vendor(200, 1100, stdout="pipe:[8]")
    time_chain.run(300, ["python3", "/home/astribot/core/sdk_server/ptp_monitor.py"], opened=held)
    time_chain.step()
    assert time_chain.killed == killed


def test_a_pid_that_is_another_process_by_now_is_not_signalled(time_chain, monkeypatch, capsys):
    time_chain.vendor(100, 1000)
    time_chain.vendor(200, 1100)
    read, last = vendor_chain.copies, []

    def reused(pid, command):
        time_chain.end(pid)
        time_chain.run(pid, command, 9000)

    def copies():
        found = read()
        last.append(found)
        if len(last) == 2:  # between the choice and the signals
            reused(100, ["bash"])
            reused(101, ["/usr/sbin/phc2sys", "-s", "enp2s0", "-c", "CLOCK_REALTIME", "-w", "-m", "-S", "1.0"])
        return found
    monkeypatch.setattr(vendor_chain, "copies", copies)
    time_chain.step()
    assert time_chain.killed == []
    assert "Pid 100 is not that process any more: not signalled" in capsys.readouterr().out


def test_a_clock_back_after_a_power_cut_is_jumped_within_a_millisecond_and_keeps_its_learned_rate(time_chain):
    time_chain.vendor(100, 1000)
    for _ in range(3):  # learned: the oscillator runs fast
        time_chain.offset = 0.0008
        time_chain.step()
    learned = clock.Servo(total=json.load(open(clock.SERVO))["sum"]).rate()
    assert learned < 0
    # After the boot, 3 ms off, its driver not started yet: jumped, at the learned rate, even with a Run holding
    # the robot (RLark's work waits for no Run).
    (time_chain.host / "in-use" / "fleet-station").write_text("Run run_a")
    time_chain.offset = 0.003
    label, report = time_chain.step()
    assert label == "slewing" and time_chain.adjusted == [("/dev/ptp0", None, -0.003), ("/dev/ptp0", learned, None)]
    # The driver runs: never jumped, steered.
    time_chain.run(300, ["/opt/astribot_driver"])
    label, report = time_chain.step()
    assert label == "slewing" and [step for _, _, step in time_chain.adjusted] == [None]


def test_a_jump_is_not_repeated_before_the_system_clock_has_followed_it(time_chain, monkeypatch, capsys):
    # The system clock follows the hardware clock's jump only seconds later (phc2sys): measured before that, the
    # offset still reads as it was, and a second jump by it would double it, again and again.
    time_chain.vendor(100, 1000)
    now, passes, steps = [0.0], [], []
    monkeypatch.setattr(clock.time, "monotonic", lambda: now[0])

    def offset(source):
        followed = not steps or now[0] - steps_at[-1] >= 30  # the system clock catches up 30 s after a jump
        return (-11.9 + (sum(steps) if followed else sum(steps[:-1])), 0.0004)
    steps_at = []
    monkeypatch.setattr(clock, "adjust", lambda device, ppm=None, step=None: step is not None and (
        steps.append(step), steps_at.append(now[0])))
    monkeypatch.setattr(ntp, "measure", offset)

    def sleep(seconds):
        passes.append(seconds)
        if len(passes) >= 12:  # a thread an earlier test left may take the twelfth
            raise KeyboardInterrupt
        now[0] += seconds
    monkeypatch.setattr(clock.time, "sleep", sleep)
    with pytest.raises(KeyboardInterrupt):
        clock.main()
    assert steps == [11.9] and capsys.readouterr().out.count("Stepped") == 1


def test_ntp_for_the_orin_is_served_once_the_robots_network_is_up(monkeypatch):
    class Server:
        bound = 0

        def __init__(self, *_):
            pass

        def __enter__(self):
            return self

        def __exit__(self, *_):
            pass

        def bind(self, address):
            Server.bound += 1
            if Server.bound == 1:
                raise OSError(99, "Cannot assign requested address")

        def recvfrom(self, size):
            raise KeyboardInterrupt

    waits = []
    monkeypatch.setattr(ntp.socket, "socket", Server)
    monkeypatch.setattr(clock.time, "sleep", waits.append)
    with pytest.raises(KeyboardInterrupt):
        ntp.serve("192.168.0.10")
    assert Server.bound == 2 and waits == [ntp.RETRY_SERVE_SECONDS]


def test_an_exchange_queued_on_a_busy_link_steers_nothing_and_a_silent_site_keeps_the_learned_rate(time_chain, monkeypatch):
    time_chain.vendor(100, 1000)
    time_chain.offset = 0.0008
    time_chain.step()
    learned = clock.Servo(total=json.load(open(clock.SERVO))["sum"]).rate()
    # 300 ms "off" over a 900 ms round trip: no jump, though the robot is idle, and the rate held.
    time_chain.offset, time_chain.round_trip = -0.3, 0.9
    label, report = time_chain.step()
    assert label == "imprecise" and report["round_trip_ms"] == 900.0 and time_chain.adjusted == [("/dev/ptp0", learned, None)]
    # 1.1 s behind over the same link: at least 650 ms of it is proven, and steered by (no jump).
    time_chain.offset = -1.1
    label, report = time_chain.step()
    (device, ppm, step), = time_chain.adjusted
    assert label == "imprecise" and step is None and ppm > learned + 100
    monkeypatch.setattr(ntp, "measure", lambda source: (_ for _ in ()).throw(OSError("no answer")))
    time_chain.published.clear(), time_chain.adjusted.clear()
    waits = []

    def stop(seconds):
        waits.append(seconds)
        raise KeyboardInterrupt
    monkeypatch.setattr(clock.time, "sleep", stop)
    with pytest.raises(KeyboardInterrupt):
        clock.main()
    assert time_chain.published[0][0] == "unreachable" and time_chain.adjusted == [("/dev/ptp0", learned, None)]
    assert waits == [clock.RETRY_SECONDS]


def test_a_lost_or_late_exchange_is_skipped(monkeypatch):
    import struct

    class Connection:
        def __init__(self, *_):
            self.sent, self.replies = [], [None, "late", "own"]  # the first is lost, the second's reply is late

        def __enter__(self):
            return self

        def __exit__(self, *_):
            pass

        def settimeout(self, _):
            pass

        def sendto(self, request, _):
            self.sent.append(request)

        def recv(self, _):
            kind = self.replies.pop(0) if self.replies else "own"
            if kind is None:
                raise ntp.socket.timeout
            request = self.sent[-2 if kind == "late" else -1]
            server = struct.unpack("!2I", self.sent[-1][40:48])
            if kind == "late":
                self.replies.insert(0, "own")
            return bytes(24) + request[40:48] + struct.pack("!4I", *server, *server)
    monkeypatch.setattr(ntp.socket, "socket", Connection)
    offset, round_trip = ntp.measure("hub", exchanges=2)
    assert abs(offset) < 0.01 and round_trip < 0.01
    monkeypatch.setattr(Connection, "recv", lambda self, _: (_ for _ in ()).throw(ntp.socket.timeout))
    with pytest.raises(OSError):
        ntp.measure("hub")


def test_two_phc2sys_that_follow_different_nics_are_contested_and_nobodys_surplus(time_chain):
    time_chain.vendor(100, 1000)
    time_chain.vendor(200, 1100, interface="enp5s0")
    label, report = time_chain.step()
    assert label == "contested" and report["surplus"] == 0 and not time_chain.killed


UVCKEEP = b"the stream keeper"
UVCKEEP_MD5 = hashlib.md5(UVCKEEP).hexdigest()


def make_orin(tmp_path, monkeypatch, payloads=(), head="rlark_head_color_depth.yaml", ntp_names=""):
    """An Orin keeper with the payload directories given ({name: {file: text}}), its login in tmp_path."""
    monkeypatch.setattr(orin.orin_ssh.tempfile, "mkdtemp", lambda dir: str(tmp_path))
    monkeypatch.setattr(orin.orin_ssh, "ACCESS", str(tmp_path))
    monkeypatch.setattr(orin.orin_host, "HOST", str(tmp_path))
    monkeypatch.setattr(orin.orin_payloads, "HOST", str(tmp_path))
    monkeypatch.setattr(orin.orin_cameras, "CAMERAS", str(tmp_path))
    monkeypatch.setattr(orin, "PAYLOADS", tmp_path / "payloads")
    monkeypatch.setattr(orin.kube, "event", lambda *arguments, **options: None)
    for name, files in dict(payloads).items():
        for file, text in files.items():
            (tmp_path / "payloads" / name / file).parent.mkdir(parents=True, exist_ok=True)
            (tmp_path / "payloads" / name / file).write_text(text)
    return orin.Orin(dict(orin.kube.profile(TUNER / "node_profile.env"), S1U_ORIN_NTP_NAMES=ntp_names), head, UVCKEEP)


def orin_facts(**there):
    """remote/orin_facts.py's answer: every key, those of an Orin with nothing there but ``there``."""
    program = (ORIN / "remote/orin_facts.py").read_text()
    keys = re.findall(r"^    (\w+)=", program.partition("\nfacts = dict(")[2], re.M)
    answers = {**dict.fromkeys(keys, ""), "accessory_monitor": "unreached",
               "accessory_monitor_age": "-1", "uptime": "0", **there}
    return json.dumps(answers).encode()


def test_a_stopped_clock_leaves_no_trim_behind(tmp_path, monkeypatch):
    """12-01: returned to its vendor, a robot kept the trim its servo had last set, and its clock ran off at it."""
    asked = []
    monkeypatch.setattr(clock, "adjust", lambda device, ppm=None, step=None: asked.append((device, ppm)))
    state = tmp_path / "clock.json"
    monkeypatch.setattr(clock.os.path, "exists", lambda path, real=os.path.exists: real(state if path == "/host/clock.json" else path))
    monkeypatch.setattr(clock.os, "remove", lambda path: state.unlink())
    monkeypatch.setattr(clock, "open", lambda path, *rest: open(state, *rest), raising=False)
    clock.untrim()
    assert asked == []
    state.write_text(json.dumps(dict(device="/dev/ptp0", frequency_ppm=-500.0)))
    clock.untrim()
    clock.untrim()
    assert asked == [("/dev/ptp0", 0.0)]


def test_a_payload_has_one_version_of_its_files_and_a_changed_host_key_stops_everything_until_confirmed(tmp_path, monkeypatch):
    robot = make_orin(tmp_path, monkeypatch, {"quest-bridge": {"install": "#!/bin/sh\n", "bridge/bridge.py": "x"}})
    version, archive = robot.payloads["quest-bridge"]
    names = {member.name: member for member in tarfile.open(fileobj=io.BytesIO(archive))}
    assert set(names) == {"install", "bridge/bridge.py", "rlark.env", "VERSION"} and names["install"].mode == 0o755
    env = tarfile.open(fileobj=io.BytesIO(archive)).extractfile("rlark.env").read().decode()
    assert "S1U_ROS_IP_ADDRESS=192.168.0.10\n" in env and "S1U_ORIN_USER=astribot\n" in env
    # The version is the payload's files', not the robot's addresses.
    assert orin.orin_payloads.payload(tmp_path / "payloads/quest-bridge", {})[0] == version
    (tmp_path / "payloads/quest-bridge/bridge/bridge.py").write_text("y")
    assert orin.orin_payloads.payload(tmp_path / "payloads/quest-bridge", {})[0] != version
    # An Orin presenting another host key than the trusted one: nothing is sent to it until a person confirms the
    # presented fingerprint on the Node.
    monkeypatch.setenv("S1U_NODE_WANTED", "installed")
    sent, trusted = [], []
    monkeypatch.setattr(robot.login, "scan", lambda: ("ssh-ed25519 NEW", "SHA256:new"))
    record = {"fingerprint": "SHA256:old", "at": "2026-11-13T00:00:00Z", "how": "first use"}
    monkeypatch.setattr(robot.trust, "known", lambda: ("ssh-ed25519 OLD", record))
    monkeypatch.setattr(robot.login, "ssh", lambda *arguments, **options: sent.append(arguments) or done())
    monkeypatch.setattr(robot.trust, "accept", lambda *arguments: trusted.append(arguments) or {"how": arguments[2]})
    monkeypatch.setattr(orin.orin_ssh.subprocess, "run", lambda *a, **k: type("R", (), {"stdout": "256 SHA256:old host (ED25519)"})())
    assert robot.reconcile()["label"] == "no_access" and not sent  # the secret is not mounted
    (tmp_path / "password").write_text("p\n")
    result = robot.reconcile()
    assert result["label"] == "identity_changed" and not sent and not trusted and result["trust"] == record
    assert (result["trusted_fingerprint"], result["presented_fingerprint"]) == ("SHA256:old", "SHA256:new")
    robot.trust.confirm = robot.trust.rotated = "SHA256:other"
    assert robot.reconcile()["label"] == "identity_changed" and not trusted
    robot.trust.confirm = "SHA256:new"
    monkeypatch.setattr(orin.orin_host, "keep_host", lambda robot, key: (
        [], dict(power_mode="0000", camera_timestamps="patched", time_chain_down="")))
    # Waiting for a person is no failure: the next look is a minute later, not backed off.
    robot.state["failures"] = 0
    monkeypatch.setattr(orin.orin_payloads, "place", lambda *arguments: ([], None, {}))
    assert robot.reconcile()["label"] == "ok" and trusted == [("ssh-ed25519 NEW", "SHA256:new", "confirmed")]
    # The key RLark gave the Orin at the robot's join is on the Node before the Orin shows it: no person is asked.
    robot.trust.confirm, robot.trust.rotated = None, "SHA256:new"
    assert robot.reconcile()["label"] == "ok" and trusted[1:] == [("ssh-ed25519 NEW", "SHA256:new", "rotated by RLark")]
    stopped = PROFILE["S1U_ORIN_STOPPED"].strip('"')
    script = "/usr/bin/python3 /home/astribot/astribot_workspace/astribot_device_driver/led_driver/led1.py /dev/ttyLED0"
    assert re.search(stopped, script) and not re.search(stopped, "bash -c pkill -e -f -- '%s' || true" % stopped)


def status_command(names):
    return orin.orin_ssh.script("payload_status.sh", "astribot", *names.split())


def as_root(home, command):
    """``command`` of Login.sudo run by a real shell in PATH's ``home``/bin, the account's home directory ``home``."""
    (home / "bin").mkdir(exist_ok=True)
    (home / "bin/getent").write_text("#!/bin/sh\necho $2:x:1000:1000::%s:/bin/bash\n" % home)
    (home / "bin/getent").chmod(0o755)
    return subprocess.run(["sh", "-c", command], capture_output=True, text=True, env={"PATH": "%s/bin:/usr/bin:/bin" % home})


def test_a_payload_the_return_stopped_is_started_again_on_its_version(tmp_path):
    """A return keeps the payload's files and removes its service: the takeover starts it without a switch."""
    payload = tmp_path / "rl" / "quest-bridge"
    payload.mkdir(parents=True)
    (payload / "install").write_text("#!/bin/sh\necho \"${1:-install}\" >> %s/calls\n"
                                     "[ \"$1\" != status ] || { [ -e %s/calls ] && grep -q restart %s/calls && echo active=active || echo active=inactive; }\n"
                                     % ((tmp_path,) * 3))
    (payload / "install").chmod(0o755)
    command = status_command("quest-bridge")
    assert as_root(tmp_path, command).stdout == "payload=quest-bridge\nactive=active\n"
    assert (tmp_path / "calls").read_text().split() == ["status", "install", "restart", "status"]
    # Running: only read.
    (tmp_path / "calls").write_text("restart\n")
    assert as_root(tmp_path, command).returncode == 0
    assert (tmp_path / "calls").read_text().split() == ["restart", "status", "status"]


def test_a_payload_is_unpacked_anew_and_removed_by_its_own_install_script(tmp_path):
    left = tmp_path / "rl/bridge.1/left-by-one-cut-short"
    left.parent.mkdir(parents=True)
    left.touch()
    _, archive = orin.orin_payloads.payload(ORIN / "remote", {})
    unpack = orin.orin_ssh.script("unpack_payload.sh", "bridge.1")
    home = {"HOME": str(tmp_path), "PATH": "/usr/bin:/bin"}
    subprocess.run(["sh", "-c", unpack], input=archive, check=True, env=home)
    assert not left.exists() and (tmp_path / "rl/bridge.1/VERSION").exists()
    assert subprocess.run(["sh", "-c", unpack], input=b"cut short", capture_output=True, env=home).returncode
    remove = orin.orin_ssh.script("remove_payload.sh", "astribot", "bridge.1")
    assert as_root(tmp_path, remove).returncode == 0  # never unpacked whole: nothing to run
    (tmp_path / "rl/bridge.1/install").write_text("#!/bin/sh\necho \"$1\"; exit 3\n")
    (tmp_path / "rl/bridge.1/install").chmod(0o755)
    removed = as_root(tmp_path, remove)
    assert (removed.stdout, removed.returncode) == ("remove\n", 3)


def test_payloads_are_placed_switched_when_the_host_is_free_and_removed_when_no_longer_declared(tmp_path, monkeypatch):
    robot = make_orin(tmp_path, monkeypatch, {"quest-bridge": {"install": "#!/bin/sh\n"}})
    version = robot.payloads["quest-bridge"][0]
    (tmp_path / "rollout").write_text("allowed\n")
    on, sent = {"declared": "old-thing", "quest-bridge": ""}, []

    def ssh(key, remote, data=b"", password=False):
        sent.append(remote)
        if remote.startswith("echo declared="):
            return done("".join("%s=%s\n" % item for item in on.items()).encode())
        return done()

    monkeypatch.setattr(robot.login, "ssh", ssh)
    monkeypatch.setattr(robot.login, "sudo", lambda key, remote: sent.append("sudo " + remote) or done())
    # Before the node tuner holds the robot's maintenance lease for it (somebody uses the robot, its wave or its
    # place has not come): the new version goes on the Orin and is installed, not switched to.
    (tmp_path / "rollout").write_text("waiting: in use (fleet-station: the Station serves Run 20261116)\n")
    facts = dict(power_mode="0000", camera_timestamps="patched")
    waiting = orin.orin_payloads.place(robot, "KEY", **facts)[1]
    assert waiting == "quest-bridge %s is on the Orin; it starts with the robot's maintenance" % version
    assert "sudo ~/rl/quest-bridge.%s/install" % version in sent and not [line for line in sent if "install restart" in line]
    # The payload no longer declared goes, by its own removal first; the list on the Orin is the Addon's.
    assert "sudo " + orin.orin_ssh.script("remove_payload.sh", "astribot", "old-thing") in sent
    assert sent[-1] == "mkdir -p ~/rl && echo quest-bridge > ~/rl/.rlark-payloads"
    # The tuner's word: switched to.
    (tmp_path / "rollout").write_text("allowed\n")
    sent.clear()
    on["declared"] = "quest-bridge"
    _, waiting, states = orin.orin_payloads.place(robot, "KEY", **facts)
    assert waiting is None
    assert sent.index("sh -s quest-bridge %s" % version) < sent.index("sudo ~/rl/quest-bridge.%s/install restart" % version)
    assert states == {"quest-bridge": dict(wanted=version, running=version)}
    # One the Orin does not unpack or install (its disk is full): the version before stays, neither switched nor deleted.
    on["quest-bridge"] = "0123456789abcdef"
    for failing in ("tar -xz", "/install"):
        sent.clear()
        with monkeypatch.context() as broken:
            for way in ("ssh", "sudo"):
                broken.setattr(robot.login, way, lambda *arguments, real=getattr(robot.login, way): (
                    real(*arguments), done(returncode=1))[failing in arguments[1]])
            states = orin.orin_payloads.place(robot, "KEY", **facts)[2]
        assert states == {"quest-bridge": dict(wanted=version, running="0123456789abcdef")}
        assert not [line for line in sent if line.startswith("sh -s") or "install restart" in line]
    on["quest-bridge"] = ""
    # An Orin out of MAXN (here MODE_30W) is switched, rebooting if it must, only under the same lease.
    facts["power_mode"] = "0002"
    (tmp_path / "rollout").write_text("waiting: wave 0\n")
    assert orin.orin_payloads.place(robot, "KEY", **facts)[1].startswith("the MAXN power mode starts with the robot's maintenance")
    assert "sudo nvpmodel -m 0 --force" not in sent
    (tmp_path / "rollout").write_text("allowed\n")
    orin.orin_payloads.place(robot, "KEY", **facts)
    assert "sudo nvpmodel -m 0 --force" in sent
    facts["power_mode"] = "0000"
    (tmp_path / "rollout").write_text("waiting: wave 0\n")
    sent.clear()
    assert orin.orin_payloads.place(robot, "KEY", **facts)[1].endswith("it starts with the robot's maintenance")
    on["quest-bridge"] = version
    sent.clear()
    assert orin.orin_payloads.place(robot, "KEY", **facts)[1] is None and [line for line in sent if line.startswith("sudo")] == [
        "sudo " + status_command("quest-bridge")]


def test_a_payloads_service_that_is_down_or_restarts_itself_makes_the_orin_not_ok_and_says_which(tmp_path, monkeypatch):
    # lamp-bridge 11-26: a day of crash loop on an Orin whose Node said ok.
    robot = make_orin(tmp_path, monkeypatch, {"quest-bridge": {"install": "#!/bin/sh\n"}, "lamp-bridge": {"install": "#!/bin/sh\n"}})
    versions = {name: version for name, (version, _) in robot.payloads.items()}
    monkeypatch.setenv("S1U_NODE_WANTED", "installed")
    (tmp_path / "password").write_text("p\n")
    (tmp_path / "rollout").write_text("allowed\n")
    monkeypatch.setattr(robot.login, "scan", lambda: ("ssh-ed25519 K", "SHA256:k"))
    monkeypatch.setattr(robot.trust, "known", lambda: ("ssh-ed25519 K", {}))
    monkeypatch.setattr(orin.orin_host, "keep_host", lambda robot, key: (
        [], dict(power_mode="0000", camera_timestamps="patched", time_chain_down="")))
    on = dict(declared="lamp-bridge quest-bridge", **versions)
    status = {"lamp-bridge": "active=active\nsub=running\nrestarts=0\nsince=Thu 2026-11-26 09:00:00 CST\nage=30000\n",
              "quest-bridge": "active=active\nsub=running\nrestarts=0\nsince=Thu 2026-11-26 17:15:02 CST\nage=600\n"
                              "log=2026-11-26T17:15:02+0800 orin bridge[1]: " + "x" * 300 + "\nlog=no headset on adb\n"}

    def ssh(key, remote, data=b"", password=False):
        if remote.startswith("echo declared="):
            return done("".join("%s=%s\n" % item for item in on.items()).encode())
        return done(b"SERIAL" if "serial-number" in remote else b"")

    sudo = []
    monkeypatch.setattr(robot.login, "ssh", ssh)
    monkeypatch.setattr(robot.login, "sudo", lambda key, remote: sudo.append(remote) or done(
        "".join("payload=%s\n%s" % (name, status[name]) for name in shlex.split(remote)[5:]).encode()))
    monkeypatch.setattr(orin.kube, "patch_node", lambda metadata: None)
    result = robot.reconcile()
    assert result["label"] == "ok" and result["error"] is None
    assert sudo == [status_command("lamp-bridge quest-bridge")]
    quest = result["payloads"]["quest-bridge"]
    assert (quest["wanted"], quest["running"]) == (versions["quest-bridge"],) * 2
    assert quest["health"] == dict(active="active", sub="running", restarts=0, since="Thu 2026-11-26 17:15:02 CST", age=600,
                                   log=[("2026-11-26T17:15:02+0800 orin bridge[1]: " + "x" * 300)[:200], "no headset on adb"])
    # Restarted by systemd two minutes ago: down, though active now; a restart of long ago is not.
    status["lamp-bridge"] = status["lamp-bridge"].replace("restarts=0", "restarts=14").replace("age=30000", "age=120")
    status["quest-bridge"] = status["quest-bridge"].replace("restarts=0", "restarts=2")
    result = robot.reconcile()
    assert (result["label"], result["error"]) == ("payload_down", "lamp-bridge: active (running), 14 automatic restarts, 120 s in this state")
    # Not active: down whatever its restarts; both named.
    status["quest-bridge"] = status["quest-bridge"].replace("active=active\nsub=running", "active=failed\nsub=failed")
    assert robot.reconcile()["error"] == ("lamp-bridge: active (running), 14 automatic restarts, 120 s in this state; "
                                          "quest-bridge: failed (failed), 2 automatic restarts, 600 s in this state")
    # A payload still waiting to be switched to says nothing yet: its running version is not the declared one.
    on["quest-bridge"] = "0123456789abcdef"
    (tmp_path / "rollout").write_text("waiting: wave 0\n")
    result = robot.reconcile()
    assert "health" not in result["payloads"]["quest-bridge"] and sudo[-1] == status_command("lamp-bridge")


def test_the_uplink_is_one_file_and_its_setup_script_is_the_addons(tmp_path, monkeypatch):
    unit = (ORIN / "s1u-orin-uplink.service").read_text()
    setup = orin.orin_host.uplink_setup()
    assert unit in setup and "s1u-orin-uplink %s" % hashlib.sha256(unit.encode()).hexdigest()[:16] in setup
    # The script a new robot's Orin gets from Station API is this one, byte for byte.
    assert (CATALOG / "bootstrap/orin-uplink.sh").read_text() == setup
    (tmp_path / "systemctl").write_text("#!/bin/sh\necho \"$*\" >> %s/systemctl.calls\n[ \"$1\" != is-active ] || echo active\n" % tmp_path)
    (tmp_path / "systemctl").chmod(0o755)
    placed = setup.replace("/etc/systemd/system/s1u-orin-uplink.service", str(tmp_path / "placed.service"))
    for _ in range(2):
        subprocess.run(["sh"], input=placed, text=True, check=True, env={"PATH": "%s:/usr/bin:/bin" % tmp_path})
    assert (tmp_path / "placed.service").read_bytes() == unit.encode()
    assert (tmp_path / "systemctl.calls").read_text().count("daemon-reload") == 1
    # On the Orin: a unit not there yet is placed by its setup script, which starts it: no restart beyond that (its stop
    # step would drop the x86's forwarding for a moment).
    robot = make_orin(tmp_path, monkeypatch)
    there = dict(unit="", active="active", forwarding="1", addresses="192.168.31.5", camera="", power_mode="0002",
                 host_keys="ecdsa-sha2-nistp256 AAAAE2Vj=,ssh-ed25519 AAAAC3Nz,")
    sent = []

    def ssh(key, remote, data=b"", password=False):
        sent.append(remote)
        if remote.startswith("python3 - "):
            return done(orin_facts(**there))
        return done(b"1000\n" if remote == "id -u" else b"")

    monkeypatch.setattr(robot.login, "ssh", ssh)
    monkeypatch.setattr(robot.login, "sudo", lambda key, remote: sent.append("sudo " + remote) or done())
    orin.orin_host.keep_host(robot, "KEY")
    assert "sudo sh -c 'sh ~astribot/rl/.s1u-orin-uplink.sh'" in sent
    assert (tmp_path / "orin_addresses").read_text() == "192.168.31.5\n"
    # The Orin's host keys of every kind, for the vendor account's known_hosts on the x86 (node_profile.sh).
    assert (tmp_path / "orin_host_keys").read_text() == "ecdsa-sha2-nistp256 AAAAE2Vj=\nssh-ed25519 AAAAC3Nz\n"
    # The cameras of both vendors are the account's: Orbbec's (head, torso) and the wrists' RealSense.
    assert "sudo " + orin.orin_ssh.script("place_camera_rule.sh", "astribot", "/etc/udev/rules.d/70-s1u-camera.rules", "2bc5", "8086") in sent
    # The unit as it is, the rule there: nothing as root.
    there.update(unit=hashlib.sha256(unit.encode()).hexdigest(), power_mode="0000",
                 camera='SUBSYSTEM=="usb", ATTR{idVendor}=="2bc5", OWNER="1000", MODE="0660" '
                        'SUBSYSTEM=="usb", ATTR{idVendor}=="8086", OWNER="1000", MODE="0660"')
    sent.clear()
    orin.orin_host.keep_host(robot, "KEY")
    assert not [line for line in sent if line.startswith("sudo")]
    # What is asked, run by a real python3 on a machine without any of it: every answer under its own name.
    probe = next(line for line in sent if line.startswith("python3 - "))
    # Its host keys are the test's, one of them without a comment.
    (tmp_path / "ssh_host_ed25519_key.pub").write_text("ssh-ed25519 AAAAC3Nz\n")
    (tmp_path / "ssh_host_ecdsa_key.pub").write_text("ecdsa-sha2-nistp256 AAAAE2Vj= root@orin\n")
    program = (ORIN / "remote/orin_facts.py").read_text().replace("/etc/ssh/", "%s/" % tmp_path)
    asked = subprocess.run(probe.split(), input=program, capture_output=True, text=True).stdout
    assert list(json.loads(asked)) == ["unit", "active", "forwarding", "addresses", "camera", "ntp_hosts", "host_keys", "time_chain", "time_chain_log", "time_chain_ntp", "time_chain_running", "camera_driver", "head_firmware", "vendor_ros", "power_mode", "camera_library", "accessory_monitor", "accessory_monitor_age", "uptime"]
    assert json.loads(asked)["host_keys"] == "ecdsa-sha2-nistp256 AAAAE2Vj=,ssh-ed25519 AAAAC3Nz,"


def test_removing_takes_back_what_the_orin_got_and_sends_nothing_to_one_never_trusted(tmp_path, monkeypatch):
    import camera_timestamps
    monkeypatch.setenv("S1U_NODE_WANTED", "removed")
    robot = make_orin(tmp_path, monkeypatch)
    (tmp_path / "password").write_text("p\n")
    sent, patched = [], []

    def ssh(key, remote, data=b"", password=False):
        sent.append(remote)
        return done(b"declared=quest-bridge\n" if remote.startswith("echo declared=") else b"")

    monkeypatch.setattr(robot.login, "scan", lambda: ("ssh-ed25519 KEY", "SHA256:key"))
    monkeypatch.setattr(robot.login, "ssh", ssh)
    monkeypatch.setattr(robot.login, "sudo", lambda key, remote: sent.append("sudo " + remote) or done())
    monkeypatch.setattr(orin.kube, "patch_node", patched.append)
    monkeypatch.setattr(robot.trust, "known", lambda: (None, None))
    assert robot.reconcile()["label"] == "removed" and not sent and not patched  # never trusted: never touched
    # Without the login: removed where no host key was ever trusted, else it cannot say.
    (tmp_path / "password").unlink()
    assert robot.reconcile()["label"] == "removed" and not sent
    monkeypatch.setattr(robot.trust, "known", lambda: ("ssh-ed25519 KEY", {"fingerprint": "SHA256:key"}))
    assert robot.reconcile()["label"] == "no_access" and not sent
    (tmp_path / "password").write_text("p\n")
    monkeypatch.setattr(robot.trust, "known", lambda: ("ssh-ed25519 KEY", {"fingerprint": "SHA256:key"}))
    (tmp_path / "in-use").mkdir()  # a Run that uses the robot is no reason to wait (user 12-10)
    (tmp_path / "in-use/fleet-station").write_text("attached\n")
    assert robot.reconcile()["label"] == "removed"
    assert "sudo " + orin.orin_ssh.script("remove_payload.sh", "astribot", "quest-bridge") in sent
    # The vendor's camera files back, and its driver started on them.
    assert sent.index("sh -s cameras 192.168.0.11 192.168.0.10") == sent.index("python3 - " + shlex.quote(camera_timestamps.changed_files())) + 1
    assert sent[-1] == "sh -s Documents/system_setup.sh ' rlark-operator:'"  # take_back.sh, which ends the login, last
    assert patched == [{"annotations": {orin.orin_trust.HOST_KEY: None, orin.orin_trust.TRUST: None, orin.orin_trust.SERIAL: None}}]


def on_the_orin(home, program, *arguments, commands={}):
    """``program`` of orin/remote as Login.run sends it, run by a real shell in ``home``."""
    (home / "bin").mkdir(exist_ok=True)
    for name, body in commands.items():
        (home / "bin" / name).write_text("#!/bin/sh\n%s\n" % body)
        (home / "bin" / name).chmod(0o755)
    login = orin.Login("192.168.0.11", "astribot")
    login.ssh = lambda key, remote, data: subprocess.run(
        ["sh", "-c", remote], input=data, capture_output=True, cwd=home, env={"PATH": "%s/bin:/usr/bin:/bin" % home, "HOME": str(home)})
    return login.run("KEY", "remote/" + program, *arguments)


def test_what_the_orins_account_runs_does_it_and_is_taken_back(tmp_path, monkeypatch):
    monkeypatch.setattr(orin.orin_ssh.tempfile, "mkdtemp", lambda dir: str(tmp_path))
    # The vendor's process ended and commented out of its launcher once; its pattern is no file name for the shell.
    launcher, pattern = tmp_path / "Documents/system_setup.sh", PROFILE["S1U_ORIN_STOPPED"].strip('"')
    launcher.parent.mkdir()
    (tmp_path / "led_driver").mkdir()
    (tmp_path / "led_driver/led1.py").touch()
    launcher.write_text("roscore\npython3 led_driver/led1.py /dev/ttyLED0\n")
    for _ in range(2):
        ended = on_the_orin(tmp_path, "end_stopped.sh", pattern, "Documents/system_setup.sh",
                            commands=dict(pkill='printf "%s\\n" "$@" > $HOME/asked; echo "python3 killed (pid 7)"; exit 1'))
        assert (ended.returncode, ended.stdout, ended.stderr) == (0, b"python3 killed (pid 7)\n", b"")
        assert launcher.read_text() == "roscore\n#s1u-stopped# python3 led_driver/led1.py /dev/ttyLED0\n"
        assert (tmp_path / "asked").read_text().splitlines() == ["-e", "-f", "--", pattern]
    # A payload switched to: the older version goes, what else is there stays. A directory in the link's place is refused.
    old, new = "0" * 16, "1" * 16
    for path in ("bridge", "bridge." + old, "bridge." + new, "bridge-two." + old, "bridge.before_" + old):
        (tmp_path / "rl" / path).mkdir(parents=True)
    refused = on_the_orin(tmp_path, "switch_payload.sh", "bridge", new)
    assert refused.returncode and refused.stderr and (tmp_path / "rl" / ("bridge." + old)).exists()
    (tmp_path / "rl/bridge").rmdir()
    assert on_the_orin(tmp_path, "switch_payload.sh", "bridge", new).returncode == 0
    assert sorted(path.name for path in (tmp_path / "rl").iterdir()) == [
        "bridge", "bridge-two." + old, "bridge." + new, "bridge.before_" + old]
    assert os.readlink(tmp_path / "rl/bridge") == "bridge." + new
    (tmp_path / "rl" / ("bridge." + old)).mkdir()
    assert on_the_orin(tmp_path, "switch_payload.sh", "bridge", old).returncode == 0
    assert os.readlink(tmp_path / "rl/bridge") == "bridge." + old and not (tmp_path / "rl" / ("bridge." + new)).exists()
    # Taken back: the launcher as the vendor had it, only the vendor's key left.
    (tmp_path / ".ssh").mkdir()
    (tmp_path / ".ssh/authorized_keys").write_text(
        "ssh-rsa VENDOR vendor\nssh-ed25519 PERSON rlark-operator:desk\nssh-ed25519 SITE s1u-robot\n")
    (tmp_path / "rl/.rlark-payloads").touch()
    assert on_the_orin(tmp_path, "take_back.sh", "Documents/system_setup.sh", orin.orin_keys.OPERATOR).returncode == 0
    assert launcher.read_text() == "roscore\npython3 led_driver/led1.py /dev/ttyLED0\n"
    assert (tmp_path / ".ssh/authorized_keys").read_text() == "ssh-rsa VENDOR vendor\n"
    assert not (tmp_path / "rl/.rlark-payloads").exists()


def test_facts_that_were_not_read_say_why(tmp_path, monkeypatch):
    robot = make_orin(tmp_path, monkeypatch)
    monkeypatch.setattr(robot.login, "ssh", lambda *arguments, **options: done(b"unit=\n", 255, b"Connection reset by peer\n"))
    with pytest.raises(RuntimeError, match="Connection reset by peer"):
        orin.orin_host.keep_host(robot, "KEY")


def test_the_orin_resets_a_camera_by_its_serial_once_per_request(tmp_path, monkeypatch):
    """s1u_01 11-13 22:40: the head camera's own stream wedged and no restart of the vendor's camera driver brought it
    back. The camera service asks through a file the two containers share; the reset is the Orin account's (the
    cameras' rule), of the one device whose serial the vendor's camera_info.json gives the camera."""
    robot = make_orin(tmp_path, monkeypatch)
    sent, answer = [], [json.dumps(dict(reset=dict(head_rgbd="bus 002 dev 008"), failed={})), 0]
    monkeypatch.setattr(robot.trust, "known", lambda: ("ssh-ed25519 KEY", {}))
    monkeypatch.setattr(robot.login, "ssh", lambda key, remote, *a, **k: sent.append(remote) or done(
        b"repowered 2-3.3\n" if remote.startswith("sudo") else answer[0].encode(), answer[1], b"PermissionError: [Errno 13]\n"))
    orin.orin_cameras.camera_pass(robot)
    assert not sent  # no request
    (tmp_path / "reset-request").write_text(json.dumps({"id": "a" * 32, "cameras": ["head_rgbd"]}))
    orin.orin_cameras.camera_pass(robot)
    assert sent[0] == "python3 - head_rgbd"
    result = json.loads((tmp_path / "reset-result").read_text())
    assert set(result) == {"id", "ok", "detail", "reset", "missing", "failed", "unanswering", "finished_at"}  # the contract with the camera service
    assert result["id"] == "a" * 32 and result["ok"] and result["detail"] == "reset ok head_rgbd bus 002 dev 008"
    assert result["reset"] == ["head_rgbd"] and result["missing"] == []
    orin.orin_cameras.camera_pass(robot)
    assert len(sent) == 1  # the same request once
    # A restart of the container: the result beside the request says it was done.
    again = make_orin(tmp_path, monkeypatch)
    monkeypatch.setattr(again.login, "ssh", lambda *a, **k: sent.append("again") or done())
    orin.orin_cameras.camera_pass(again)
    assert len(sent) == 1 and again.camera["reset"]["id"] == "a" * 32
    # Two cameras asked for, one of them not on the bus: said, and not ok.
    (tmp_path / "password").write_text("of the test\n")
    monkeypatch.setattr(orin.orin_cameras, "FOUND_SECONDS", 0)
    (tmp_path / "reset-request").write_text(json.dumps({"id": "b" * 32, "cameras": ["head_rgbd", "left_wrist_rgbd"]}))
    orin.orin_cameras.camera_pass(robot)
    # The hubs' empty ports get their power anew for it, as root, and it is looked for again.
    assert sent[-3] == "python3 - head_rgbd left_wrist_rgbd" and sent[-2].startswith("umask 022; mkdir -p ~/rl && cat > ~/rl/.s1u-usb-repower.py")
    assert sent[-1] == "sudo -k -S -p '' python3 ~astribot/rl/.s1u-usb-repower.py "
    result = json.loads((tmp_path / "reset-result").read_text())
    assert not result["ok"] and result["detail"] == ("reset ok head_rgbd bus 002 dev 008; repowered 2-3.3; "
                                                     "back on the bus: none; no USB device of left_wrist_rgbd")
    assert result["reset"] == ["head_rgbd"] and result["missing"] == ["left_wrist_rgbd"]
    repower = tmp_path / "usb_repower.py"
    repower.write_text((ORIN / "remote/usb_repower.py").read_text().replace("/sys/bus/usb/devices", str(tmp_path / "hubs")).replace(
        "/dev/bus/usb/%03d/%03d", str(tmp_path / "node-%03d-%03d")).replace("OFF_SECONDS = 3", "OFF_SECONDS = 0"))
    for name, keys in (("usb2", dict(bDeviceClass="09")), ("2-3", dict(bDeviceClass="09", maxchild="3", busnum="2", devnum="5")),
                       ("2-3.1", dict(bDeviceClass="ef")), ("2-3.2", dict(bDeviceClass="ef"))):
        (tmp_path / "hubs" / name).mkdir(parents=True)
        for key, value in keys.items():
            (tmp_path / "hubs" / name / key).write_text(value + "\n")
    (tmp_path / "node-002-005").touch()  # no USB device: each request is refused, and said
    said = subprocess.run([sys.executable, str(repower), "2-3.2"], capture_output=True, text=True, check=True).stdout.splitlines()
    assert [line.split(" ")[0] for line in said] == ["2-3.3", "2-3.2"] * 2 + ["repowered", "2-3.3"]
    assert said[4] == "repowered 2-3.3 2-3.2"
    # A hub that answers: its empty port is connected, to a camera whose USB 3 link trains and carries nothing.
    hub = """import struct
class fcntl:
    def ioctl(node, request, transfer):
        kind, asked, _, port, size, _, answer = struct.unpack("@BBHHHIP", transfer)
        if (kind, asked, port, size) == (0xA3, 0, 3, 4):
            ctypes.memmove(answer, struct.pack("<HH", 0x0263, 0), 4)
"""
    said = subprocess.run([sys.executable, "-c", repower.read_text().replace("import fcntl\n", hub)],
                          capture_output=True, text=True, check=True).stdout
    assert said == "repowered 2-3.3\nunanswering 2-3.3\n"
    # Told of a camera that stays away, less the ports whose device came late.
    facts = dict(cameras=dict(torso_rgbd=dict(path="2-3.4", device=9)))
    with monkeypatch.context() as patch:
        patch.setattr(orin.orin_cameras, "FOUND_SECONDS", 0.01)
        patch.setattr(orin.orin_cameras.time, "sleep", lambda seconds: None)
        patch.setattr(orin.orin_cameras, "camera_facts", lambda robot: facts)
        patch.setattr(robot.login, "sudo", lambda key, remote: done(b"repowered 2-3.3 2-3.4\nunanswering 2-3.3 2-3.4\n"))
        assert orin.orin_cameras.repower(robot, "KEY", ["head_rgbd"], {}) == (
            "repowered 2-3.3 2-3.4, unanswering 2-3.3 2-3.4", [], ["2-3.3"])
    # A reset that did not run says neither: the camera service asks again later.
    (tmp_path / "reset-request").write_text(json.dumps({"id": "c" * 32, "cameras": ["head_rgbd"]}))
    answer[:] = ["", 1]
    orin.orin_cameras.camera_pass(robot)
    result = json.loads((tmp_path / "reset-result").read_text())
    assert result["detail"] == "PermissionError: [Errno 13]" and "reset" not in result and "missing" not in result
    # A reset that hangs (a wedged device) ends with ssh's timeout: done all the same, and not done again.
    (tmp_path / "reset-request").write_text(json.dumps({"id": "f" * 32, "cameras": ["head_rgbd"]}))

    def hung(*arguments, **keywords):
        sent.append("hung")
        raise subprocess.TimeoutExpired("ssh", 180)

    monkeypatch.setattr(robot.login, "ssh", hung)
    orin.orin_cameras.camera_pass(robot)
    orin.orin_cameras.camera_pass(robot)
    result = json.loads((tmp_path / "reset-result").read_text())
    assert sent.count("hung") == 1 and result["id"] == "f" * 32 and not result["ok"]
    assert result["detail"] == "TimeoutExpired: Command 'ssh' timed out after 180 seconds"
    # The script on an Orin: the device whose serial is the camera's, whatever its vendor, and no other.
    (tmp_path / "camera_info.json").write_text(json.dumps(
        {"head_rgbd": "CL8TC53000T", "torso_rgbd": "CP0HC5300034", "left_wrist_rgbd": "261123074156"}))
    script = (ORIN / "remote/usb_reset.py").read_text().replace("/sys/bus/usb/devices", str(tmp_path / "sys")).replace(
        "/dev/bus/usb/%03d/%03d", str(tmp_path / "dev/%03d-%03d")).replace("RETURN_SECONDS = 15", "RETURN_SECONDS = 1").replace(
        "fcntl.ioctl(node, USBDEVFS_RESET)", "node.write(b'reset')").replace("/etc/config/camera_info.json", str(tmp_path / "camera_info.json"))
    for name, serial, bus, number in (("2-1.3", "CL8TC53000T", 2, 8), ("2-3.2.6", "CP0HC5300034", 2, 9),
                                      ("2-3.4.4", "261123074156", 2, 10), ("1-1", None, 1, 3)):
        (tmp_path / "sys" / name).mkdir(parents=True)
        for key, value in (("serial", serial), ("busnum", bus), ("devnum", number)):
            if value is not None:
                (tmp_path / "sys" / name / key).write_text("%s\n" % value)
    (tmp_path / "dev").mkdir()

    def reset(program, *names):
        return json.loads(subprocess.run([sys.executable, "-c", program, *names], capture_output=True, text=True, check=True).stdout)

    assert reset(script, "head_rgbd", "left_wrist_rgbd", "right_wrist_rgbd") == dict(
        reset=dict(head_rgbd="bus 002 dev 008", left_wrist_rgbd="bus 002 dev 010"), failed={})
    assert (tmp_path / "dev/002-008").read_bytes() == b"reset" and (tmp_path / "dev/002-010").read_bytes() == b"reset"
    assert not (tmp_path / "dev/002-009").exists() and not (tmp_path / "dev/001-003").exists()
    # One the kernel refuses (a device gone from under its sysfs entry) is said, and the others are still reset.
    (tmp_path / "dev/002-008").unlink()
    (tmp_path / "dev/002-008").mkdir()
    assert reset(script, "head_rgbd", "left_wrist_rgbd") == dict(
        reset=dict(left_wrist_rgbd="bus 002 dev 010"), failed=dict(head_rgbd="Is a directory"))
    # One whose reset makes it re-enumerate is reset, though the kernel says "No such device"; one that stays away
    # is not on the bus.
    (tmp_path / "dev/002-008").rmdir()
    for comes_back, expected in ((True, dict(head_rgbd="bus 002 dev 011")), (False, {})):
        does = "(USB / '2-1.3/devnum').write_text('11')" if comes_back else "(USB / '2-1.3/serial').unlink()"
        (tmp_path / ("dev/002-0%s" % ("08" if comes_back else "11"))).touch()
        gone = script.replace("node.write(b'reset')", does + "; raise OSError(19, 'No such device')")
        assert reset(gone, "head_rgbd") == dict(reset=expected, failed={})


def test_the_orin_says_where_each_camera_is_and_what_it_shows_of_a_stuck_one(tmp_path, monkeypatch):
    """s1u-03 11-21: the head's Femto Bolt behind two hubs on the root port of the other cameras, its colour stream
    stopped while depth went on, the vendor's process running, no USB error. The facts are read as the Orin's account."""
    info = {"head_rgbd": "CL83C530054", "torso_rgbd": "CP0T2630001C", "left_wrist_rgbd": "261123074156"}
    (tmp_path / "camera_info.json").write_text(json.dumps(info))
    sysfs = tmp_path / "sys"
    for name, keys in (("usb2", dict(serial="3610000.xhci", idVendor="1d6b", idProduct="0003")),
                       ("2-3", dict(idVendor="0bda", idProduct="0420", bDeviceClass="09")),
                       ("2-3.3", dict(idVendor="0424", idProduct="5806", bDeviceClass="09")),
                       ("2-3.4", dict(idVendor="0424", idProduct="5806", bDeviceClass="09")),
                       ("2-3.3.3", dict(serial="CL83C530054", devnum="13", speed="5000", idVendor="2bc5", idProduct="0809", bcdDevice="0115")),
                       ("2-3.4.6", dict(serial="CP0T2630001C", devnum="10", speed="5000", idVendor="2bc5", idProduct="0809", bcdDevice="0114")),
                       ("2-3.4.3", dict(serial="218622270001", idVendor="8086", idProduct="0b64"))):  # a wrist swapped
        (sysfs / name).mkdir(parents=True)
        for key, value in dict(dict(bDeviceClass="ef"), **keys).items():
            (sysfs / name / key).write_text(value + "\n")
    for name, driver in (("2-3.3.3:1.0", "usbfs"), ("2-3.4.6:1.0", "uvcvideo")):
        (sysfs / name).mkdir()
        (tmp_path / "drivers" / driver).mkdir(parents=True)
        (sysfs / name / "driver").symlink_to(tmp_path / "drivers" / driver)
    stamp = lambda ago: time.strftime("[%m/%d %H:%M:%S.000001]", time.localtime(time.time() - ago))
    (tmp_path / "OrbbecSDK.log.txt").write_text("".join(line + "\n" for line in (
        "x" * 400000,
        "OB_SENSOR_COLOR Streaming... a line of a stack trace, without a stamp",
        stamp(60) + "[warning][1][Pipeline.cpp:377] Wait for frame timeout, you can try to increase the wait time!",
        stamp(40) + "[debug][3021309][VideoSensor.cpp:427] OB_SENSOR_COLOR Streaming... frameRate=30.2fps",
        stamp(39) + "[debug][3021311][VideoSensor.cpp:427] OB_SENSOR_DEPTH Streaming... frameRate=30.1fps",
        stamp(30) + "[warning][1][Pipeline.cpp:377] Wait for frame timeout, you can try to increase the wait time!",
        stamp(20) + "[warning][1][Pipeline.cpp:377] Wait for frame timeout, you can try to increase the wait time!",
        stamp(2) + "[debug][3021311][VideoSensor.cpp:427] OB_SENSOR_DEPTH Streaming... frameRate=30.1fps")))
    script = (ORIN / "remote/camera_facts.py").read_text().replace('"/sys/bus/usb/devices"', repr(str(sysfs))).replace(
        "/etc/config/camera_info.json", str(tmp_path / "camera_info.json")).replace("~/Log/OrbbecSDK.log.txt", str(tmp_path / "OrbbecSDK.log.txt")).replace(
        "/tmp/uvckeep.log", str(tmp_path / "uvckeep.log"))
    # The head's stream keeper: brought back twice in the last hour, once by the file before this one, and
    # one stop that five tries did not end.
    kept = lambda ago, what: "%s.001 88 endpoint 81: %s after 1 ms\n" % (
        time.strftime("%Y-%m-%d %H:%M:%S", time.localtime(time.time() - ago)), what)
    (tmp_path / "uvckeep.log.old").write_text(kept(3700, "brought back") + kept(3500, "brought back"))
    (tmp_path / "uvckeep.log").write_text(kept(30, "went on by itself") + kept(20, "brought back")
                                         + 5 * kept(9, "stopped, halt cleared") + kept(8, "given up"))
    facts = json.loads(subprocess.run([sys.executable, "-"], input=script, capture_output=True, text=True, check=True).stdout)
    assert facts["cameras"] == {
        "head_rgbd": dict(path="2-3.3.3", device=13, speed=5000, vendor="2bc5", product="0809", release="0115",
                          hubs=["0bda:0420", "0424:5806"], driver="usbfs"),
        "torso_rgbd": dict(path="2-3.4.6", device=10, speed=5000, vendor="2bc5", product="0809", release="0114",
                           hubs=["0bda:0420", "0424:5806"], driver="uvcvideo")}
    assert facts["sdk"]["color"] in (40, 41) and facts["sdk"]["depth"] in (2, 3) and facts["sdk"]["timeouts"] == 2  # after colour's last
    assert facts["stops"] == 2 and facts["process"] is False and facts["others"] == ["2-3.4.3 8086:0b64 "]
    assert facts["hubs"] == ["2-3 0bda:0420", "2-3.3 0424:5806", "2-3.4 0424:5806"] and len(facts["serials"]) == len(info)
    # Asked by the camera service: the facts once, a line for each camera, and where each one is for its report.
    robot = make_orin(tmp_path, monkeypatch)
    sent = []
    monkeypatch.setattr(robot.login, "ssh", lambda key, remote, data=b"", *a: sent.append((key, remote, data)) or done(
        json.dumps(dict(facts, process=True, sdk=dict(color=40, depth=2, timeouts=2))).encode()))
    orin.orin_cameras.camera_pass(robot)
    assert not sent  # no request, and nothing to log in with before the first pass
    (tmp_path / "diagnose-request").write_text(json.dumps({"id": "d" * 32, "cameras": ["head_rgbd", "torso_rgbd", "left_wrist_rgbd"]}))
    orin.orin_cameras.camera_pass(robot)
    assert json.loads((tmp_path / "diagnose-result").read_text())["cameras"] == dict.fromkeys(
        ["head_rgbd", "torso_rgbd", "left_wrist_rgbd"], "Orin 没有回答")
    robot.trust.kept = dict(key="ssh-ed25519 KEY", trust=None, serial=None)
    (tmp_path / "diagnose-request").write_text(json.dumps({"id": "e" * 32, "cameras": ["head_rgbd", "torso_rgbd", "left_wrist_rgbd"]}))
    orin.orin_cameras.camera_pass(robot)
    assert sent == [("ssh-ed25519 KEY", "python3 -", (ORIN / "remote/camera_facts.py").read_bytes())]
    result = json.loads((tmp_path / "diagnose-result").read_text())
    assert set(result) == {"id", "cameras", "finished_at"} and result["id"] == "e" * 32 and robot.camera["diagnose"] == result
    assert result["cameras"] == {
        "head_rgbd": "在 USB 2-3.3.3（5000M，经 2 级 hub）；厂商相机进程在跑；Orbbec SDK：彩色停了（40 秒前），深度仍在，之后等帧超时 2 次",
        "torso_rgbd": "在 USB 2-3.4.6（5000M，经 2 级 hub）；厂商相机进程在跑",  # uvcvideo's, not the SDK's
        "left_wrist_rgbd": "USB 上没有它（camera_info.json 的序列号 %s；USB 上的其它设备：2-3.4.3 8086:0b64 ；"
                           "hub：2-3 0bda:0420、2-3.3 0424:5806、2-3.4 0424:5806）；厂商相机进程在跑" % info["left_wrist_rgbd"]}
    assert json.loads((tmp_path / "usb").read_text()) == {
        "head_rgbd": dict(path="2-3.3.3", device=13, speed=5000, hubs=["0bda:0420", "0424:5806"], product="0809", release="0115", stops=2),
        "torso_rgbd": dict(path="2-3.4.6", device=10, speed=5000, hubs=["0bda:0420", "0424:5806"], product="0809", release="0114")}
    orin.orin_cameras.camera_pass(robot)
    assert len(sent) == 1  # the same request once
    # An Orin without the SDK's log: said so, not taken for both streams stopped.
    (tmp_path / "OrbbecSDK.log.txt").unlink()
    assert json.loads(subprocess.run([sys.executable, "-"], input=script, capture_output=True, text=True, check=True).stdout)["sdk"] is None
    monkeypatch.setattr(robot.login, "ssh", lambda *a, **k: done(json.dumps(dict(facts, process=True, sdk=None)).encode()))
    assert orin.orin_cameras.diagnose_cameras(robot, ["head_rgbd"])["cameras"]["head_rgbd"] == "在 USB 2-3.3.3（5000M，经 2 级 hub）；厂商相机进程在跑；Orbbec SDK：没有日志"


def test_a_trusted_host_key_is_kept_on_the_robot_at_once(tmp_path, monkeypatch):
    robot = make_orin(tmp_path, monkeypatch)
    monkeypatch.setattr(orin.orin_trust, "KEPT", str(tmp_path / "orin_trust.json"))
    calls = []
    monkeypatch.setattr(orin.kube, "patch_node", calls.append)
    robot.trust.serial = "17"
    record = robot.trust.accept("ssh-ed25519 NEW", "SHA256:new", "confirmed")
    kept = json.loads((tmp_path / "orin_trust.json").read_text())
    assert kept == dict(key="ssh-ed25519 NEW", trust=record, serial="17") and record["how"] == "confirmed"
    assert calls[0]["annotations"][orin.orin_trust.CONFIRM] is None  # the confirmation is used up


def test_the_facts_need_no_time_source_variable(tmp_path):
    """11-14: Fleet's v0.11.7 tuner still restarted on a robot without a time source: its facts step (set -u) read the
    variable RLark does not render for an empty timeSource, printed nothing, and the tuner's KeyError followed."""
    line = next(line for line in (TUNER / "node_facts.sh").read_text().splitlines() if "site time source=" in line)
    said = subprocess.run(["bash", "-c", "set -u; %s" % line], capture_output=True, text=True,
                          env={"PATH": "/usr/bin:/bin"})
    assert said.returncode == 0 and said.stdout == "site time source=\n"


def test_the_tuner_tells_the_device_layer_which_robot_this_is_and_publishes_its_self_check(tmp_path, monkeypatch):
    monkeypatch.setattr(node_host, "HOST", str(tmp_path))
    monkeypatch.setenv("S1U_ROLL_CALL", '{"nod": {}}')
    labels = {"rlark.io/robot-id": "s1u_07", "rlark.io/robot-body": "s1u_observer"}
    # Not before the host's CPUs follow the profile, nor without the admission record's labels.
    node_tuner.identify(labels, "kubelet-restart-required")
    node_tuner.identify({"rlark.io/robot-id": "s1u_07"}, "ok")
    assert not (tmp_path / "robot.json").exists()
    node_tuner.identify(labels, "drift")
    assert json.loads((tmp_path / "robot.json").read_text()) == {"robot_identifier": "s1u_07", "body": "s1u_observer"}
    # The robot's name is its label's, whatever the node is called; a changed label is followed.
    node_tuner.identify(dict(labels, **{"rlark.io/robot-id": "s1u_08"}), "ok")
    assert json.loads((tmp_path / "robot.json").read_text())["robot_identifier"] == "s1u_08"
    # The roll call's gestures as the Addon gives them, and none once it gives none.
    assert (tmp_path / "roll-call.json").read_text() == '{"nod": {}}\n'
    monkeypatch.setenv("S1U_ROLL_CALL", "")
    node_tuner.identify(labels, "ok")
    assert not (tmp_path / "roll-call.json").exists()
    # The self-check as the device layer leaves it: none yet, then each failed item by name.
    assert node_report.self_check() == ("pending", "{}")
    (tmp_path / "self-check.json").write_text(json.dumps(dict(
        state="failed", round="unpowered", failed=["相机 wrist_left"], checked_at=1794700000.0, items=[
            dict(name="ROS master", ok=True, detail="192.168.0.10:11311"),
            dict(name="相机 wrist_left", ok=False, detail="没有帧")])))
    value, annotation = node_report.self_check()
    assert value == "failed" and json.loads(annotation) == dict(
        round="unpowered", checked_at=1794700000.0, failed=[dict(name="相机 wrist_left", detail="没有帧")])
    # Details too long for the annotation are cut inside: it stays JSON within 2000 characters, every item named.
    (tmp_path / "self-check.json").write_text(json.dumps(dict(
        state="failed", round="powered", checked_at=1794700000.0, items=[
            dict(name="关节 %d" % joint, ok=False, detail='驱动报错 "E%d"\n' % joint * 100) for joint in range(5)])))
    value, annotation = node_report.self_check()
    assert len(annotation) <= 2000 and [item["name"] for item in json.loads(annotation)["failed"]] == [
        "关节 %d" % joint for joint in range(5)]


def test_the_hosts_threads_leave_the_device_layers_cpus_and_get_theirs_back(tmp_path):
    """The robot passes between its vendor and RLark without a restart, so the kernel isolates nothing for the device
    layer: every thread that may run on its CPUs is moved off them, one its owner pinned elsewhere is left alone, and
    park gives them back what the kernel gives them. Two processes of this test stand for the host's."""
    (tmp_path / "host_cpus.py").write_text((TUNER / "host_cpus.py").read_text().replace(
        'glob.glob("/proc/[0-9]*/task/[0-9]*/stat")', '["/proc/%s/task/%s/stat" % (pid, pid) for pid in os.environ["PIDS"].split()]'))
    script = (TUNER / "node_profile.sh").read_text().rsplit('case "${1:-}" in', 1)[0].replace(
        "HOST_CPUS=/usr/local/sbin/rlark-s1u-host-cpus", "HOST_CPUS=%s" % (tmp_path / "host_cpus.py"))
    host, pinned, device = sorted(os.sched_getaffinity(0))[:3]
    (tmp_path / "library.sh").write_text(script)
    wide, one = (subprocess.Popen(["sleep", "30"]) for _ in range(2))
    os.sched_setaffinity(wide.pid, {host, pinned, device})
    os.sched_setaffinity(one.pid, {pinned})

    def host_cpus(verb):
        return subprocess.run(["bash", "-c", """set -e; source %s/library.sh
S1U_HOST_CPUS=%d,%d S1U_VENDOR_REALTIME_CPUS=999 S1U_SDK_CPUS=%d S1U_DEVICE_CPUS=%d S1U_KUBERNETES_CPUS=%d S1U_VENDOR_DRIVER=astribot_driver
host_cpus %s""" % (tmp_path, host, pinned, device, device, device, verb)], capture_output=True, text=True, check=True,
                              env={"PATH": "/usr/bin:/bin", "PIDS": "%d %d" % (wide.pid, one.pid)}).stdout.strip()

    assert host_cpus("check") == "sleep:1" and host_cpus("move") == "sleep:1" and host_cpus("check") == ""
    assert (os.sched_getaffinity(wide.pid), os.sched_getaffinity(one.pid)) == ({host, pinned}, {pinned})
    host_cpus("reset")
    assert device in os.sched_getaffinity(wide.pid) and os.sched_getaffinity(one.pid) == {pinned}
    for process in (wide, one):
        process.kill()
        process.wait()


def test_the_helper_an_earlier_image_installed_takes_what_a_new_profile_passes(tmp_path):
    """While the API server is away a new image applies before it installs, so node_profile.sh runs the helper of another
    version: the command line between them, the profile's own CPU lists, stays as every version has it."""
    script = (TUNER / "node_profile.sh").read_text()
    function = script[script.index("host_cpus() {"):script.index("queueing() {")]
    (tmp_path / "helper.py").write_text("import json, sys; print(json.dumps(sys.argv[1:]))")
    said = subprocess.run(["bash", "-c", """set -eu; HOST_CPUS=%s
S1U_HOST_CPUS=0-2,16-19 S1U_VENDOR_REALTIME_CPUS=3-5 S1U_SDK_CPUS=6 S1U_DEVICE_CPUS=7-9 S1U_KUBERNETES_CPUS=10-15
S1U_VENDOR_DRIVER=astribot_driver; drop_ins() { echo kubelet; }
%s
host_cpus move""" % (tmp_path / "helper.py", function)], capture_output=True, text=True, check=True).stdout
    assert json.loads(said) == ["move", "--host", "0-2,16-19", "--realtime", "3-5", "--device", "6,7-9",
                                "--kubernetes", "10-15", "--driver", "astribot_driver", "--units", "kubelet"]


def test_a_robot_whose_clock_is_off_has_its_driver_stopped_for_the_jump_whoever_holds_it(tmp_path, monkeypatch):
    """C8: a clock more than 100 ms off the site's is jumped, and the clock container jumps only with the driver
    stopped: the tuner lowers the robot to powered for it, whether or not a Run holds or uses it (user 12-10), and
    lets it up again once it is."""
    robot = Tuned(monkeypatch, tmp_path, status="ok     everything\n")

    def follow(offset_ms, seconds=60.0):
        robot.now += seconds
        robot.calls.clear()
        (tmp_path / "clock.json").write_text(json.dumps(dict(offset_ms=offset_ms, at=robot.now - 5)))
        node_tuner.follow("p1", "10.254.240.1")

    # Also where nothing restarts a robot by itself (S1U_NODE_REBOOT "never"): a ready robot's clock 618 s off
    # would otherwise slew for two weeks.
    monkeypatch.setenv("S1U_NODE_REBOOT", "never")
    robot.labels.update({maintenance.POWER_STATE: "ready"})
    (tmp_path / "claim").write_text(json.dumps(dict(holder="run_a")))
    robot.said[("up", "clock")] = "astribot_driver runs\n"
    follow(6082.6)
    lease = robot.lease()
    assert (lease["kind"], lease["power"], lease["held"]) == ("clock", "powered", True)
    assert robot.maintenance() == ("lowering", "astribot_driver runs")
    robot.said[("up", "clock")] = ""
    follow(6082.6)
    assert robot.maintenance()[0] == "acting" and robot.lease()["held"]
    # Jumped: the lease is given up and the power service brings the driver back.
    follow(3.1)
    assert robot.maintenance() == ("none", "") and robot.lease()["kind"] == ""
    # A contested clock has no offset to jump by; nothing to end now, the robot is left alone.
    robot.now += 60.0
    (tmp_path / "clock.json").write_text(json.dumps(dict(contested=2, surplus=0, at=robot.now - 5)))
    node_tuner.follow("p1", "10.254.240.1")
    assert robot.maintenance() == ("none", "") and robot.lease()["kind"] == ""
    # Surplus copies of the vendor's time chain: the driver is stopped for their end, of a robot nobody holds.
    robot.now += 60.0
    (tmp_path / "clock.json").write_text(json.dumps(dict(contested=2, surplus=2, at=robot.now - 5)))
    node_tuner.follow("p1", "10.254.240.1")
    assert robot.maintenance() == ("acting", "ending 2 surplus copies of the vendor's time chain") and robot.lease()["held"]
    follow(3.1)
    assert robot.maintenance() == ("none", "") and robot.lease()["kind"] == ""
    # A jump that does not come is given up, the driver let up again.
    follow(-250.0)
    follow(-250.0)
    follow(-250.0, seconds=maintenance.CLOCK_SECONDS)
    assert robot.maintenance()[0] == "failed" and robot.lease()["kind"] == ""


def test_a_robot_cut_off_from_the_site_is_lowered_and_restarted_when_its_gateway_asks(tmp_path, monkeypatch):
    # s1u-01-x86, 11-27: the tunnel stayed down for hours with nobody on site; nothing restarted the robot.
    robot = Tuned(monkeypatch, tmp_path / "run")
    (tmp_path / "run").mkdir(exist_ok=True)
    link = tmp_path / "link.json"
    monkeypatch.setattr(link_restart, "LINK_FILE", str(link))
    booted = next(int(line.split()[1]) for line in open("/proc/stat") if line.startswith("btime"))
    robot.now = booted + 3600.0
    assert link_restart.relink() is False  # no gateway file: nothing asked
    link.write_text(json.dumps(dict(state="down", since=robot.now - 400, restart=dict(id=2, at=booted - 60, why="w"))))
    assert link_restart.relink() is False  # asked before this boot: done
    link.write_text(json.dumps(dict(state="down", since=robot.now - 400, restart=dict(id=3, at=robot.now - 5, why="w"))))
    # None begins under an emergency stop or a fault: somebody may be at the robot.
    (tmp_path / "run/power-state").write_text("estop")
    assert link_restart.relink() is False and not (tmp_path / "run/maintenance").exists()
    (tmp_path / "run/power-state").write_text("ready")
    robot.said[("up", "host")] = "astribot_driver runs\n"
    assert link_restart.relink() is True and ("reboot",) not in robot.calls
    lease = robot.lease()
    assert (lease["kind"], lease["of"], lease["power"], lease["held"]) == ("host", "link restart 3", "off", True)
    robot.said[("up", "host")] = ""  # the power service stopped the driver, let the arms sink, powered off
    robot.now += 30
    assert link_restart.relink() is True and robot.calls[-1] == ("reboot",) and robot.lease()["since"] == lease["since"]
    # The vendor's restart is under way: kept down for it, and not asked for again.
    robot.calls.clear()
    robot.now += maintenance.LOWER_SECONDS
    assert link_restart.relink() is True and not robot.calls and robot.lease()["held"]
    # Not restarted after all: given up, the robot back to its desired state, until the gateway asks again.
    robot.now += 1
    assert link_restart.relink() is False and robot.lease()["kind"] == ""
    assert link_restart.relink() is False and robot.lease()["kind"] == "" and not robot.calls
    link.write_text(json.dumps(dict(state="down", since=robot.now - 900, restart=dict(id=5, at=robot.now, why="w"))))
    assert link_restart.relink() is True and robot.calls[-1] == ("reboot",)
    # Another maintenance that holds the robot is left alone; a tunnel that answers again asks for nothing.
    maintenance.lease(kind="payload", of="payload x", power="ready", why="p", since=robot.now, held=True)
    link.write_text(json.dumps(dict(state="down", since=robot.now, restart=dict(id=4, at=robot.now, why="w"))))
    assert link_restart.relink() is False and robot.lease()["of"] == "payload x"
    link.write_text(json.dumps(dict(state="up", since=robot.now, restart=dict(id=4, at=robot.now, why="w"))))
    assert link_restart.relink() is False


def test_the_tuner_declares_itself_the_owner_of_a_robots_restart_and_takes_it_back_on_removal(tmp_path, monkeypatch):
    # The gateway asks for a restart only of a machine whose restart something owns (restart-owner beside link.json).
    owner = tmp_path / "restart-owner"
    monkeypatch.setattr(node_tuner, "RESTART_OWNER", str(owner))
    monkeypatch.setattr(node_host, "HOST", str(tmp_path))
    (tmp_path / "kubelet.conf").write_text("    server: https://cp.site.rlark.internal:6443\n")
    monkeypatch.setattr(node_tuner, "KUBELET_CONFIG", str(tmp_path / "kubelet.conf"))
    monkeypatch.setenv("NODE_NAME", "s1u-01-x86")
    monkeypatch.setattr(node_tuner.shutil, "copy", lambda *paths: None)
    monkeypatch.setattr(node_host, "host", lambda *arguments, quiet=False: (0, ""))
    monkeypatch.setattr(node_report, "publish", lambda *arguments, **annotations: None)
    monkeypatch.setattr(node_tuner.kube, "node_metadata", lambda timeout=10: dict(labels={node_tuner.CATEGORY: "robot"}))

    class Stop(Exception):
        pass

    def stop(*arguments):
        raise Stop

    monkeypatch.setattr(node_tuner.os, "sched_setaffinity", stop)  # past the install: the loop is not this test's
    monkeypatch.setattr(node_tuner.time, "sleep", stop)
    monkeypatch.setenv("S1U_NODE_WANTED", "installed")
    with pytest.raises(Stop):
        node_tuner.main()
    assert owner.read_text() == "s1u-robot\n"
    # The other containers reach the API server as kubelet does, not through the service kube-proxy brings back.
    assert (tmp_path / "api-server").read_text() == "cp.site.rlark.internal:6443\n"
    monkeypatch.setenv("S1U_NODE_WANTED", "removed")
    with pytest.raises(Stop):
        node_tuner.main()
    assert not owner.exists()


def test_a_tuner_started_while_the_api_server_is_away_still_keeps_a_robot_it_installed(tmp_path, monkeypatch):
    # Its container may restart during an outage: the gateway's restart is still this tuner's to carry out.
    class Stop(Exception):
        pass

    cut_off, looks, slept = OSError("no route to host"), [], []

    def node_metadata(timeout=10):
        looks.append(True)
        raise cut_off if len(looks) < 3 else Stop

    kept = []
    monkeypatch.setattr(node_tuner, "RESTART_OWNER", str(tmp_path / "restart-owner"))
    monkeypatch.setattr(node_tuner.kube, "node_metadata", node_metadata)
    monkeypatch.setattr(node_tuner.os, "sched_setaffinity", lambda process, cpus: kept.append((process, cpus)))
    monkeypatch.setattr(node_tuner, "keep_host", lambda: kept.append("host"))
    monkeypatch.setattr(link_restart, "relink", lambda: kept.append("relink") or True)
    monkeypatch.setattr(node_tuner.time, "sleep", slept.append)

    def wait(wanted):
        looks.clear(), kept.clear(), slept.clear()
        monkeypatch.setenv("S1U_NODE_WANTED", wanted)
        with pytest.raises(Stop):
            node_tuner.node_category()
        return kept

    assert wait("installed") == [] and slept == [60, 60]  # never installed here: perhaps no robot, not touched
    (tmp_path / "restart-owner").write_text("s1u-robot\n")
    # Off the SDK's and the device layer's CPUs before anything runs on the host.
    kept_in_order = [(0, {16, 17, 18, 19}), "host", "relink"] * 2
    assert wait("installed") == kept_in_order and slept == [10, 10]
    assert wait("removed") == []
    cut_off = node_tuner.HTTPException("an answer cut in the middle")
    assert wait("installed") == kept_in_order


HANDOVER = CATALOG / "bootstrap/handover"


def handover(tmp_path, script, running=(), codes="11000000", before="", stays=False, commands_run={}, **environment):
    """A handover script with the machine's commands answered: those of ``running`` are found by pgrep, and the vendor's
    monitor publishes ``codes`` (None: it does not answer). ``commands_run``: the bodies of others, instead of theirs."""
    commands = tmp_path / "bin"
    commands.mkdir(exist_ok=True)
    for name, body in {"pgrep": 'for p in %s; do case "$*" in *$p*) [ ! -e %s/ended ] || exit 1; echo 18010; exit 0;; esac; done; exit 1' % (
                           " ".join(running) or "none-at-all", tmp_path),
                       "pkill": 'echo "pkill $*" >> %s/asked; [ "$stuck" = yes ] || touch %s/ended' % (tmp_path, tmp_path),
                       "python3": 'echo "$3 $4" >> %s/asked; case "$4" in false) [ -n "%s" ] || touch %s/ended;; esac' % (
                           tmp_path, "stays" if stays else "", tmp_path),
                       "systemd-run": 'echo "systemd-run $*" >> %s/systemctl' % tmp_path,
                       "cset": "exit 0", "udevadm": "exit 0", "systemctl": 'echo "$@" >> %s/systemctl' % tmp_path,
                       "systemd-tmpfiles": "exit 0", "sleep": "exit 0", "chown": "exit 0", "sudo": 'echo "$*" >> %s/sudo' % tmp_path,
                       "getent": "echo robot:x:1:1::%s/home:/bin/sh" % tmp_path,
                       "bash": "exit 1" if codes is None else "echo 'data: \"%s\"'; echo ---" % codes, **commands_run}.items():
        (commands / name).write_text("#!/bin/sh\n%s\n" % body)
        (commands / name).chmod(0o755)
    vendor = (HANDOVER / "vendor.sh").read_text() if script in ("idle.sh", "restore.sh") else ""  # as RLark sends them
    text = before + (vendor + (HANDOVER / script).read_text()).replace("/sys/fs/cgroup", str(tmp_path / "cgroup")).replace(
        "/etc/", "%s/etc/" % tmp_path).replace("/var/lib/", "%s/var/" % tmp_path).replace("/usr/local/sbin/", "%s/sbin/" % tmp_path).replace(
        "/run/rlark-teleoperation.sh", "%s/teleoperation.sh" % tmp_path).replace(
        "/run/rlark-vendor.sh", "%s/vendor.sh" % tmp_path).replace("/run/rlark", "%s/run" % tmp_path).replace(
        "/tmp/s1u-camera-start.log", "%s/camera-start.log" % tmp_path)
    return subprocess.run(["sh", "-s"], input=text, capture_output=True, text=True, check=True,
                          env={"PATH": "%s:/usr/bin:/bin" % commands, **environment}).stdout


def test_a_robot_is_taken_over_as_it_is_and_the_vendors_teleoperation_is_ended_and_started_again(tmp_path):
    (tmp_path / "etc/NetworkManager/system-connections").mkdir(parents=True)
    wired = tmp_path / "etc/NetworkManager/system-connections/wired"
    wired.write_text("factory")
    # The vendor's page's own messages end it, what of it ran is kept, and the return starts the same again.
    kept, asked = tmp_path / "var/rlark/handover/teleoperation", tmp_path / "asked"
    said = handover(tmp_path, "idle.sh", ["r_control_main"], codes="12000000,13000000,15100002,15210013")
    took = re.search(r"^took=(.*)\n", said, re.M)
    assert took and "teleoperation ended" in took.group(1) and said.replace(took.group(0), "") == "power=ready\nbusy=\n"
    assert kept.read_text().split() == ["teleoperation", "vr"]
    assert asked.read_text().splitlines() == ["vr_start_vr_driver false", "vr_start_teleop_driver false"]
    (tmp_path / "ended").unlink()
    asked.unlink()
    # One that does not go that way is ended by force; one that will not end keeps the robot its vendor's.
    handover(tmp_path, "idle.sh", ["r_control_main"], codes="12000000,15010000", stays=True)
    assert "pkill -TERM -f [v]r_control_main[.]py" in asked.read_text()
    (tmp_path / "ended").unlink()
    assert "结束不了" in handover(tmp_path, "idle.sh", ["r_control_main"], stays=True, stuck="yes")
    (tmp_path / "run/in-use").mkdir(parents=True)
    (tmp_path / "etc/tmpfiles.d").mkdir()
    assert handover(tmp_path, "release.sh") == "busy=\n"
    assert handover(tmp_path, "restore.sh") == "busy=\n"
    assert "systemd-run --quiet --collect --unit rlark-teleoperation /bin/sh %s/teleoperation.sh" % tmp_path in (
        tmp_path / "systemctl").read_text().splitlines()
    # It runs after the script's end, by itself: the same buttons, the VR driver first.
    kept.write_text("teleoperation\nvr\n")
    asked.unlink()
    subprocess.run(["sh", str(tmp_path / "teleoperation.sh")], check=True, env={"PATH": "%s:/usr/bin:/bin" % (tmp_path / "bin")})
    assert asked.read_text().splitlines() == ["vr_start_vr_driver true", "vr_start_teleop_driver true"]
    # Nothing of the vendor's teleoperation ran: nothing is started.
    assert not kept.exists()
    (tmp_path / "systemctl").unlink()
    assert handover(tmp_path, "restore.sh") == "busy=\n" and not (tmp_path / "systemctl").exists()
    wired.write_text("factory")
    # Wanted as it is, so that nothing lowers or raises it; what cannot be read is not guessed.
    assert "busy=读不到" in handover(tmp_path, "idle.sh", codes=None)
    for codes, power in (("11000000", "off"), ("", "off"), ("11000000,12000000", "powered"), ("12000000,13000000", "ready"), ("13000000", "ready")):
        assert re.sub(r"^took=.*\n", "", handover(tmp_path, "idle.sh", codes=codes), flags=re.M) == "power=%s\nbusy=\n" % power
    (tmp_path / "cgroup/cpuset/user").mkdir(parents=True)
    assert "cset shield" in handover(tmp_path, "idle.sh")
    (tmp_path / "cgroup/cpuset/user").rmdir()
    # The machine's network as it was is kept, and put back when the robot is returned.
    wired.write_text("profile's")
    handover(tmp_path, "idle.sh")
    assert handover(tmp_path, "release.sh") == "busy=\n"
    assert wired.read_text() == "factory" and not (tmp_path / "var/rlark/handover/system-connections").exists()
    # One that cannot be put back stays kept, and those after it are put back all the same.
    keep, blocked = tmp_path / "var/rlark/handover/system-connections", wired.parent / "cellular"
    blocked.write_text("factory")
    # A network that cannot be kept whole stops the takeover, and the next one keeps all of it.
    (tmp_path / "bin/cp").write_text("#!/bin/sh\nexit 1\n")
    (tmp_path / "bin/cp").chmod(0o755)
    assert "busy=厂商的网络配置没能完整备份" in handover(tmp_path, "idle.sh") and not keep.exists()
    (tmp_path / "bin/cp").unlink()
    handover(tmp_path, "idle.sh")
    assert sorted(path.name for path in keep.iterdir()) == ["cellular", "wired"]
    blocked.unlink()
    blocked.mkdir()
    wired.write_text("profile's")
    assert handover(tmp_path, "release.sh") == "busy=\n"
    assert wired.read_text() == "factory" and (keep / "cellular").read_text() == "factory"
    blocked.rmdir()
    assert handover(tmp_path, "release.sh") == "busy=\n"
    assert blocked.read_text() == "factory" and not keep.exists()
    # Kept with no connection in it, it does not stay to stop the next takeover from keeping the network.
    keep.mkdir()
    assert handover(tmp_path, "release.sh") == "busy=\n" and not keep.exists()


def test_a_robots_return_waits_for_the_power_service_the_addon_runs():
    waited = re.search(r"pgrep -f '([^']+)'", (HANDOVER / "release.sh").read_text()).group(1)
    commands = re.findall(r"exec python3 (/s1u/device/\S+?)[\"\]]", (HANDOVER / "../../manifests/daemonset.yaml").read_text())
    assert [command for command in commands if re.search(waited, "python3 " + command)] == ["/s1u/device/power_service.py"]


def test_a_returned_robot_keeps_its_components_and_a_robot_in_use_is_not_returned(tmp_path):
    (tmp_path / "run/in-use").mkdir(parents=True)
    (tmp_path / "run/s1u").mkdir()
    (tmp_path / "etc/tmpfiles.d").mkdir(parents=True)
    (tmp_path / "cgroup/cpuset/kubepods.slice/pod1").mkdir(parents=True)
    (tmp_path / "run/in-use/s1u-device").write_text("a session")
    assert "机器人在用（s1u-device：a session）" in handover(tmp_path, "release.sh")
    (tmp_path / "run/in-use/s1u-device").unlink()
    (tmp_path / "run/s1u/claim").write_text("{}")
    assert "有任务占用" in handover(tmp_path, "release.sh")
    assert not (tmp_path / "systemctl").exists(), "nothing is stopped of a robot in use"
    (tmp_path / "run/s1u/claim").unlink()
    tree = tmp_path / "cgroup/systemd/kubepods.slice/pod1"
    tree.mkdir(parents=True)
    # A container that outlives its kill (no such pid can be) stops the return before the runtime ends.
    (tree / "cgroup.procs").write_text("4194305\n")
    assert "有容器停不掉：4194305" in handover(tmp_path, "release.sh")
    assert (tmp_path / "systemctl").read_text() == "disable --quiet --now kubelet\n"
    (tmp_path / "systemctl").unlink()
    (tree / "cgroup.procs").write_text("")
    assert handover(tmp_path, "release.sh") == "busy=\n"
    assert not (tmp_path / "cgroup/cpuset/kubepods.slice").exists(), "the vendor's shield wants every CPU"
    asked = (tmp_path / "systemctl").read_text().splitlines()
    assert asked == ["disable --quiet --now kubelet", "disable --quiet --now containerd-fleet"]
    assert "the vendor holds" in (tmp_path / "etc/tmpfiles.d/rlark-held.conf").read_text()
    # Taken over again: the components start, and the node registers with the power the robot is wanted at.
    power = "POWER=ready.1\n"
    assert handover(tmp_path, "resume.sh", before=power).startswith("gone=/")
    for path, text in {"etc/kubernetes/kubelet.conf": "", "var/kubelet/pki/kubelet-client-current.pem": "", "sbin/rlark-s1u-profile": "",
                       "var/rlark/bootstrap/tag": "v1-abc", "etc/rlark/node-install": "f00d"}.items():
        (tmp_path / path).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / path).write_text(text)
    flags = tmp_path / "var/kubelet/kubeadm-flags.env"
    flags.write_text('KUBELET_KUBEADM_ARGS="--node-ip=1.2.3.4 --node-labels=a=b,c=d --pod-x=y"\n')
    (tmp_path / "systemctl").unlink()
    for _ in range(2):
        assert handover(tmp_path, "resume.sh", before=power) == "install-spec=v1-abc.f00d\ngone=\n"
        assert flags.read_text() == 'KUBELET_KUBEADM_ARGS="--node-ip=1.2.3.4 --node-labels=a=b,c=d,rlark.io/robot-power=ready.1 --pod-x=y"\n'
    assert not (tmp_path / "etc/tmpfiles.d/rlark-held.conf").exists()
    # The node registers as soon as it can: the kubelet starts after its runtime, and both before systemd reloads.
    assert (tmp_path / "systemctl").read_text().splitlines()[:3] == [
        "start containerd-fleet", "start --no-block kubelet rlark-s1u-profile.service", "enable --quiet kubelet containerd-fleet rlark-s1u-profile.service"]


def test_a_returned_orin_keeps_only_its_stopped_payloads_files(tmp_path):
    home = tmp_path / "home"
    for path in ("rl/quest-bridge.0123456789abcdef", ".ssh", ".android", "Documents"):
        (home / path).mkdir(parents=True)
    (home / "rl/quest-bridge").symlink_to("quest-bridge.0123456789abcdef")
    (home / "rl/quest-bridge/install").write_text("#!/bin/sh\necho $1 > %s/asked\n" % tmp_path)
    (home / "rl/quest-bridge/install").chmod(0o755)
    (home / "rl/.rlark-payloads").write_text("quest-bridge\n")
    keys = "ssh-ed25519 A vendor\nssh-ed25519 PERSON rlark-operator:desk\n"
    (home / ".ssh/authorized_keys").write_text(keys + "ssh-ed25519 B s1u-robot\n")
    (home / "Documents/system_setup.sh").write_text("#s1u-stopped# python3 led1.py\n")
    import camera_timestamps
    kept = home / camera_timestamps.KEPT.relative_to(Path.home())
    kept.mkdir()
    files = {name: home / path.relative_to(Path.home()) for path, name in camera_timestamps.FILES.items()}
    for name, path in files.items():
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text("ours")
        path.chmod(0o755)
        (kept / name).write_text("# vendor's " + name)
    scripts = files["debug_low_camera.sh"].parent
    vendor_start = "env > %s/started.new; mv %s/started.new %s/started\n" % (tmp_path, tmp_path, tmp_path)
    (kept / "debug_low_camera.sh").write_text(vendor_start)
    (scripts / "debug_stop_camera.sh").write_text("cat %s > %s/stopped\n" % (scripts / "debug_low_camera.sh", tmp_path))
    ours = hashlib.md5(b"ours").hexdigest()
    (kept / "written.json").write_text(json.dumps(dict.fromkeys(files, ours)))
    files["camera_config.vendor.yaml"].write_text("the vendor's next version")
    head = files["camera_config.vendor.yaml"].parent / "per_camera_config" / camera_timestamps.HEAD_SDK
    head.write_text("ours")
    (kept / "uvckeep.so").write_text("ours")
    (tmp_path / "etc").mkdir()
    (tmp_path / "etc/hosts").write_text("127.0.0.1 localhost\n192.168.0.10 ntp.example # s1u-robot\n")
    gone = files.pop("camera_params.astribot_camera_parameter_high.json")  # the vendor's software has it no more
    gone.unlink()
    (home / ".android/adbkey_rlark").touch()
    # As the account: what the Orin's own python3 and shells do, in its home.
    account = 'shift 2; HOME=%s PATH=/usr/bin:/bin exec "$@"' % home
    handover(tmp_path, "release-entry.sh", SUDO_USER="robot", commands_run=dict(sudo=account))
    expected = {name: "# vendor's " + name for name in files}
    expected.update({"camera_config.vendor.yaml": "the vendor's next version", "debug_low_camera.sh": vendor_start})
    assert {name: path.read_text() for name, path in files.items()} == expected and not gone.exists()
    assert all(path.stat().st_mode & 0o777 == 0o755 for path in files.values()) and not (kept / "uvckeep.so").exists()
    assert not head.exists() and (tmp_path / "etc/hosts").read_text() == "127.0.0.1 localhost\n"
    while not (tmp_path / "started").exists():
        time.sleep(0.01)  # started on its own
    assert (tmp_path / "stopped").read_text() == "ours"  # before the files changed
    assert {"ROS_IP=" + PROFILE["S1U_ORIN_IP_ADDRESS"], "ROS_MASTER_URI=http://%s:11311" % PROFILE["S1U_ROS_IP_ADDRESS"],
            "ASTRIBOT_ROS=1", "ASTRIBOT_CAMERA_INSTALL_PATH=%s" % (home / camera_timestamps.DRIVER.relative_to(Path.home()))
            } <= set((tmp_path / "started").read_text().splitlines())
    assert not (home / ".android/adbkey_rlark").exists()
    assert (tmp_path / "asked").read_text() == "remove\n"
    assert sorted(path.name for path in (home / "rl").iterdir()) == [
        ".rlark-payloads", "camera-timestamps", "quest-bridge", "quest-bridge.0123456789abcdef"]
    assert (home / ".ssh/authorized_keys").read_text() == keys
    assert (home / "Documents/system_setup.sh").read_text() == "python3 led1.py\n"
    # It runs what orin.py's own removal does: RLark's script is the one orin.py prints, byte for byte.
    text = (HANDOVER / "release-entry.sh").read_text()
    assert text == orin.orin_release.release_entry()
    assert orin.orin_host.CAMERA_RULE in text and PROFILE["S1U_ORIN_STOPPED_LAUNCHER"].split()[0] in text


def test_operator_restart_requires_current_uid_and_unexpired_intent():
    request = "operator-01234567890123456789"
    labels = {
        "rlark.io/robot-model": "s1u",
        restart_request.OPERATOR_REQUEST: request,
        restart_request.OPERATOR_REQUEST + "-uid": "original",
        restart_request.OPERATOR_REQUEST + "-expires": "200",
    }
    metadata = {"uid": "original", "labels": labels}
    assert restart_request.operator_restart(metadata) == request
    assert restart_request.operator_restart(metadata, 100)
    assert not restart_request.operator_restart(metadata, 200)
    assert not restart_request.operator_restart(dict(metadata, uid="replacement"), 100)
    assert not restart_request.operator_restart(dict(metadata, deletionTimestamp="now"), 100)
    labels["rlark.io/robot-holder"] = "vendor"
    assert not restart_request.operator_restart(metadata, 100)


def test_operator_reboot_claims_once_and_refuses_emergency_stop(tmp_path, monkeypatch):
    robot = Tuned(monkeypatch, tmp_path, status="ok     everything\n")
    command = "operator-01234567890123456789"
    robot.labels.update({
        "rlark.io/robot-model": "s1u",
        maintenance.POWER_STATE: "estop",
        restart_request.OPERATOR_REQUEST: command,
        restart_request.OPERATOR_REQUEST + "-uid": "current",
        restart_request.OPERATOR_REQUEST + "-expires": str(int(robot.now) + 120),
    })

    def metadata():
        return {"uid": "current", "resourceVersion": "7", "labels": dict(robot.labels),
                "annotations": dict(robot.annotations)}

    def publish(value, report, labels, *, expected_node=None, **annotations):
        if maintenance.OPERATOR_RESTART_STATE in annotations and maintenance.OPERATOR_RESTART_STATE not in robot.annotations:
            assert expected_node["uid"] == "current" and expected_node["resourceVersion"] == "7"
        robot.publish(value, report, labels, **annotations)

    monkeypatch.setattr(node_tuner.kube, "node_metadata", lambda timeout=10: metadata())
    monkeypatch.setattr(node_report, "publish", publish)
    robot.follow(seconds=1)
    assert ("reboot",) not in robot.calls
    # Arms fall when their motors lose power: with powerOff attended a powered robot waits for a person to power it off.
    robot.labels[maintenance.POWER_STATE] = "ready"
    monkeypatch.setenv("S1U_NODE_POWER_OFF", "attended")
    robot.follow(seconds=1)
    assert robot.maintenance()[1].startswith("its motors are on and powering them off is a person's")
    assert ("reboot",) not in robot.calls and robot.lease()["kind"] == ""
    robot.labels[maintenance.POWER_STATE] = "off"
    robot.follow(seconds=1)
    assert robot.calls.count(("reboot",)) == 1
    robot.follow(seconds=10)
    assert ("reboot",) not in robot.calls
    robot.follow(seconds=120)
    assert ("reboot",) not in robot.calls and restart_request.OPERATOR_EXPIRED not in robot.labels
    # The command's label stays on the Node: a payload's switch, which powers nothing off, does not wait for that person.
    robot.labels[maintenance.POWER_STATE] = "ready"
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(payloads={"quest-bridge": dict(wanted="56ca", running="1f00")}))
    robot.follow(seconds=1)
    assert robot.maintenance() == ("acting", "switching the Orin to quest-bridge 56ca")


def test_the_orin_sets_its_clock_by_ntp_from_its_x86(tmp_path, monkeypatch):
    """s1u-029, s1u-081 12-03: the vendor's Orin script waited for pool.ntp.org, which the site lets no NTP out to, and
    never started ptp4l and phc2sys. The Orin's NTP names are the x86, which answers with its own clock."""
    keeper = make_orin(tmp_path, monkeypatch, ntp_names="pool.ntp.org time.google.com")
    assert keeper.ntp_hosts == "192.168.0.10 pool.ntp.org # s1u-robot\n192.168.0.10 time.google.com # s1u-robot\n"
    request = bytes([0x23]) + bytes(39) + struct.pack("!2I", 3999999999, 7)
    reply = ntp.answer(request, 1795000000.25, 1795000000.5)
    assert len(reply) == 48 and reply[0] == 0x24 and reply[1] == 3  # version 4, server, stratum 3
    assert reply[24:32] == request[40:48]  # the client's transmit time as the originate time
    offset, round_trip = ntp.offset_of(reply, 1795000000.25, 1795000000.5)
    assert abs(offset) < 1e-6 and abs(round_trip) < 1e-6


def test_a_stopped_time_chain_on_the_orin_is_started_as_the_vendor_starts_it(tmp_path, monkeypatch):
    """s1u-029 12-03: the vendor's script never got past its NTP step, its monitor starting it again every 30 s."""
    robot = make_orin(tmp_path, monkeypatch)
    there = dict(unit="x", active="active", forwarding="1", addresses="192.168.31.5", camera="",
                 time_chain="ptp4l phc2sys")
    sent = []
    monkeypatch.setattr(robot.login, "ssh", lambda key, remote, *a, **k: sent.append(remote) or done(
        orin_facts(**there) if remote.startswith("python3 - ") else b"1000\n"))
    monkeypatch.setattr(robot.login, "sudo", lambda key, remote: sent.append("sudo " + remote) or done())
    orin.orin_host.keep_host(robot, "KEY")
    started = [line[len("sudo "):] for line in sent if "setsid nohup" in line]
    (tmp_path / "bin").mkdir()
    for name, body in dict(ip="echo 192.168.0.10 dev eno1 src 192.168.0.11", setsid='shift; echo "$*"').items():
        (tmp_path / "bin" / name).write_text("#!/bin/sh\n%s\n" % body)
        (tmp_path / "bin" / name).chmod(0o755)
    ran = [as_root(tmp_path, line.replace("/tmp/s1u-", "%s/s1u-" % tmp_path) + "; sleep 0.2") for line in started]
    assert [step.returncode for step in ran] == [0, 0]
    assert (tmp_path / "s1u-ptp4l.log").read_text() == "ptp4l -i eno1 -s -m -H --tx_timestamp_timeout 100\n"
    assert (tmp_path / "s1u-phc2sys.log").read_text() == "phc2sys -s eno1 -c CLOCK_REALTIME -w -m -S 1.0\n"


def test_peoples_keys_become_the_orin_accounts_and_the_orin_says_what_it_is_known_by(tmp_path, monkeypatch):
    robot = make_orin(tmp_path, monkeypatch)
    keys = tmp_path / "authorized_keys"
    monkeypatch.setattr(orin.orin_keys, "SSH_KEYS", str(keys))
    keys.write_text("ssh-ed25519 BBBB rlark-operator:5090\nssh-ed25519 AAAA rlark-operator:alexfu\n")
    home = tmp_path / "home"
    (home / ".ssh").mkdir(parents=True)
    (home / ".ssh/authorized_keys").write_text("ssh-ed25519 SITE s1u-robot\nssh-ed25519 GONE rlark-operator:left\nssh-rsa VENDOR vendor\n")
    (home / ".ssh/id_ed25519.pub").write_text("ssh-ed25519 ORINCLIENT astribot@orin\n")
    sent = []

    def ssh(key, remote, data=b"", password=False):
        # On a machine with the Orin account's files in home: the questions and the placement as a real shell runs them.
        sent.append(remote)
        remote = remote.replace("/etc/ssh/ssh_host_*_key.pub", str(tmp_path / "ssh_host_*_key.pub"))
        ran = subprocess.run(["sh", "-c", remote], input=data, capture_output=True, env=dict(os.environ, HOME=str(home)))
        return done(ran.stdout, ran.returncode, ran.stderr)

    (tmp_path / "ssh_host_ed25519_key.pub").write_text("ssh-ed25519 ORINHOST root@orin\n")
    monkeypatch.setattr(robot.login, "ssh", ssh)
    steps, known_by = orin.orin_keys.place_operator_keys(robot.login, "KEY")
    assert [step.returncode for step in steps] == [0]
    assert (home / ".ssh/authorized_keys").read_text() == (
        "ssh-ed25519 SITE s1u-robot\nssh-rsa VENDOR vendor\nssh-ed25519 AAAA rlark-operator:alexfu\nssh-ed25519 BBBB rlark-operator:5090\n")
    assert known_by == dict(account="astribot", address="192.168.0.11", host=["ssh-ed25519 ORINHOST"],
                            clients=["ssh-ed25519 ORINCLIENT"])
    # As wanted: nothing is sent but the questions.
    sent.clear()
    assert orin.orin_keys.place_operator_keys(robot.login, "KEY")[0] == [] and len(sent) == 1
    # Without the secret every key of people goes; the Addon's own login and the vendor's stay.
    keys.unlink()
    orin.orin_keys.place_operator_keys(robot.login, "KEY")
    assert (home / ".ssh/authorized_keys").read_text() == "ssh-ed25519 SITE s1u-robot\nssh-rsa VENDOR vendor\n"


def test_the_cameras_rule_and_the_ntp_names_are_placed_as_root_and_taken_back(tmp_path):
    hosts, rule = tmp_path / "hosts", tmp_path / "70-s1u-camera.rules"
    hosts.write_text("127.0.0.1 localhost\n192.168.0.10 old.example # s1u-robot\n")
    (tmp_path / "rl").mkdir()
    (tmp_path / "rl/.s1u-camera.rules").write_text("RULE\n")
    (tmp_path / "rl/.s1u-ntp-hosts").write_text("192.168.0.10 ntp.example # s1u-robot\n")
    (tmp_path / "bin").mkdir()

    def udevadm(body):
        (tmp_path / "bin/udevadm").write_text("#!/bin/sh\necho \"$*\" >> %s/udevadm.calls\n%s\n" % (tmp_path, body))
        (tmp_path / "bin/udevadm").chmod(0o755)

    def run(name, *arguments):
        return as_root(tmp_path, orin.orin_ssh.script(name, *arguments).replace("/etc/hosts", str(hosts))).returncode

    udevadm("exit 0")
    assert run("place_camera_rule.sh", "astribot", str(rule), "2bc5", "8086") == 0 and rule.read_text() == "RULE\n"
    assert (tmp_path / "udevadm.calls").read_text().splitlines() == ["control --reload-rules"] + [
        "trigger --subsystem-match=usb --attr-match=idVendor=" + vendor for vendor in ("2bc5", "8086")]
    udevadm('[ "$1" != trigger ]')  # udev did not take it: no rule is left, the next pass tries again
    assert run("place_camera_rule.sh", "astribot", str(rule), "2bc5", "8086") == 1 and not rule.exists()
    assert run("place_ntp_hosts.sh", "astribot") == 0
    assert hosts.read_text() == "127.0.0.1 localhost\n192.168.0.10 ntp.example # s1u-robot\n"
    rule.touch()
    assert run("take_back_system.sh", str(rule)) == 0
    assert hosts.read_text() == "127.0.0.1 localhost\n" and not rule.exists()


def test_the_sites_key_is_authorized_once(tmp_path):
    for _ in range(2):
        site = "ssh-ed25519 AB+C/D== s1u-robot"
        subprocess.run(["sh", "-c", orin.orin_ssh.script("place_keys.sh", site)], input=site.encode() + b"\n", check=True,
                       env={"PATH": "/usr/bin:/bin", "HOME": str(tmp_path)})
    assert (tmp_path / ".ssh/authorized_keys").read_text() == "ssh-ed25519 AB+C/D== s1u-robot\n"
    assert (tmp_path / ".ssh/authorized_keys").stat().st_mode & 0o777 == 0o600


def test_a_known_hosts_line_with_the_orins_address_and_no_key_is_replaced(tmp_path):
    # ssh-keygen -R finds no host in such a line and fails, which ended apply before people's keys were placed.
    script = (TUNER / "node_profile.sh").read_text()
    functions = script[script.index("ssh_file() {"):script.index("operator_keys_placed() {")]
    home = tmp_path / "home"
    (home / ".ssh").mkdir(parents=True)
    known = home / ".ssh/known_hosts"
    known.write_text("192.168.0.11 \n192.168.0.110 ssh-ed25519 OTHER\n")
    (tmp_path / "orin_host_keys").write_text("ssh-ed25519 ORIN\n")
    me = subprocess.run(["id", "-un"], capture_output=True, text=True).stdout.strip()
    run = subprocess.run(["bash", "-c", f"""set -Eeuo pipefail
STATE={tmp_path}; S1U_ORIN_IP_ADDRESS=192.168.0.11; S1U_ORIN_CLIENTS={me}
getent() {{ echo "{me}:x:1:1::{home}:/bin/sh"; }}
{functions}
place_orin_keys; accounts_without_orin"""], capture_output=True, text=True)
    assert run.returncode == 0 and run.stdout == "the Orin's ssh host keys in %s\n" % known, run.stdout + run.stderr
    assert known.read_text() == "192.168.0.110 ssh-ed25519 OTHER\n192.168.0.11 ssh-ed25519 ORIN\n"


def test_peoples_keys_become_the_x86_accounts_and_the_x86_says_what_it_is_known_by(tmp_path):
    script = (TUNER / "node_profile.sh").read_text()
    functions = script[script.index("ssh_file() {"):script.index("park() {")] + (TUNER / "node_facts.sh").read_text()
    home = tmp_path / "home"
    (home / ".ssh").mkdir(parents=True)
    (home / ".ssh/authorized_keys").write_text("ssh-ed25519 MINE mine\nssh-ed25519 GONE rlark-operator:left\n")
    (home / ".ssh/id_ed25519.pub").write_text("ssh-ed25519 X86CLIENT astribot@x86\n")
    (tmp_path / "operator_keys").write_text("ssh-ed25519 AAAA rlark-operator:alexfu\n")
    me = subprocess.run(["id", "-un"], capture_output=True, text=True).stdout.strip()

    def run(command):
        return subprocess.run(["bash", "-c", f"""set -Eeuo pipefail
STATE={tmp_path}; OPERATOR=" rlark-operator:"; PROFILE=/dev/null; S1U_OPERATOR_ACCOUNT={me}; S1U_ORIN_CLIENTS={me}
getent() {{ echo "{me}:x:1:1::{home}:/bin/sh"; }}
cut() {{ if [[ $* == *ssh_host_* ]]; then command cut -d' ' -f1,2 {tmp_path}/host.pub; else command cut "$@"; fi; }}
{functions}
{command}"""], capture_output=True, text=True)

    (tmp_path / "host.pub").write_text("ssh-ed25519 X86HOST root@x86\n")
    assert run("operator_keys_placed").returncode == 1
    assert run(f"place_operator_keys {tmp_path}/operator_keys").returncode == 0
    assert (home / ".ssh/authorized_keys").read_text() == "ssh-ed25519 MINE mine\nssh-ed25519 AAAA rlark-operator:alexfu\n"
    assert run("operator_keys_placed").returncode == 0
    assert json.loads(run("ssh_keys").stdout) == dict(account=me, host=["ssh-ed25519 X86HOST"], clients=["ssh-ed25519 X86CLIENT"])
    assert run("place_operator_keys /dev/null").returncode == 0
    assert (home / ".ssh/authorized_keys").read_text() == "ssh-ed25519 MINE mine\n"


def test_the_vr_headsets_are_a_state_on_the_node_with_the_adb_keys_a_headset_is_asked_to_trust(tmp_path, monkeypatch):
    """12-10: a headset plugged into the Orin is shown, named, with what keeps it from use; nothing else waits on it."""
    key = tmp_path / "adb_key"
    subprocess.run(["ssh-keygen", "-q", "-t", "rsa", "-b", "2048", "-m", "PEM", "-N", "", "-f", str(key)], check=True)
    public, fingerprint = orin.orin_vr.adb_public_key(str(key))
    encoded = base64.b64decode(public)
    words = int.from_bytes(encoded[:4], "little")
    modulus = int.from_bytes(encoded[8:8 + 4 * words], "little")
    assert words == 64 and (int.from_bytes(encoded[4:8], "little") * modulus) % (1 << 32) == (1 << 32) - 1
    assert int.from_bytes(encoded[8 + 4 * words:8 + 8 * words], "little") == pow(2, 4096, modulus)
    assert fingerprint == orin.orin_vr.adb_fingerprint(public) and len(fingerprint.split(":")) == 16
    probe = dict(adb=True, primary=public + " astribot@orin", extra=["/home/astribot/.android/adbkey_rlark"], headsets=[])
    site = ("c2l0ZQ==", "AA:BB")
    assert orin.orin_vr.vr_view(probe, site) == dict(state="none", headsets=[], keys=[
        dict(role="prompt", public=public, fingerprint=fingerprint), dict(role="site", public="c2l0ZQ==", fingerprint="AA:BB")])
    headset = lambda usb, browser=None: dict(serial="3487C10J6Q08WG", name="Quest 3S", usb=usb, browser=browser, devtools=browser)
    assert orin.orin_vr.vr_view(dict(probe, headsets=[headset("unauthorized")]), site)["state"] == "unauthorized"
    assert orin.orin_vr.vr_view(dict(probe, headsets=[headset("device", False)]), site)["state"] == "no_browser"
    assert orin.orin_vr.vr_view(dict(probe, headsets=[headset("device", True), headset("unauthorized")]), site)["state"] == "ready"
    assert orin.orin_vr.vr_view(dict(probe, adb=False, headsets=[headset("no_adb")]), None)["state"] == "no_adb"
    assert orin.orin_vr.vr_view(dict(probe, headsets=[headset("offline")]), None)["state"] == "offline"
    # The probe on a machine without an adb server: it says so, with the account's own key.
    (tmp_path / ".android").mkdir()
    (tmp_path / ".android/adbkey.pub").write_text(public + " me\n")
    script = (ORIN / "remote/vr_probe.py").read_text().replace("5037", "1").replace("fork-server", "no such server").replace(
        "/sys/bus/usb/devices", str(tmp_path / "usb"))
    for key, value in dict(idVendor="2833", bDeviceClass="00", serial="3487C10J6Q08WG", product="Quest 3S").items():
        (tmp_path / "usb/1-2").mkdir(parents=True, exist_ok=True)
        (tmp_path / "usb/1-2" / key).write_text(value + "\n")
    answer = subprocess.run([sys.executable, "-"], input=script, capture_output=True, text=True, check=True,
                            env={"HOME": str(tmp_path)}).stdout
    assert json.loads(answer) == dict(adb=False, primary=public + " me", extra=[], headsets=[headset("no_adb")])


def test_an_orin_on_the_vendors_camera_library_takes_the_tuners_lease(tmp_path, monkeypatch):
    robot = Tuned(monkeypatch, tmp_path, status="ok     everything\n")
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(camera_timestamps="vendor", payloads={}))
    robot.follow()
    assert robot.lease()["why"] == "switching the Orin to the camera timestamps" and robot.maintenance()[0] == "acting"
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(camera_timestamps="patched", payloads={}))
    robot.follow()
    assert robot.maintenance() == ("none", "") and robot.lease()["kind"] == ""
    # A library neither the vendor's nor ours is left alone: no lease for it.
    robot.annotations[maintenance.ORIN_ALL] = json.dumps(dict(camera_timestamps="unknown library 00ff", payloads={}))
    robot.follow()
    assert robot.lease()["kind"] == ""


def test_the_camera_library_is_patched_only_under_the_lease_and_the_camera_switch(tmp_path, monkeypatch):
    robot = make_orin(tmp_path, monkeypatch)
    monkeypatch.setattr(camera_switch, "LOCK", tmp_path / "driver-switch.lock")
    sent, locked, uploaded = [], [], []

    def ssh(key, remote, data=b"", password=False):
        sent.append(remote)
        if remote.startswith("python3 - rlark_head"):
            # The video container's revival must wait: the lock is held while the driver restarts.
            with open(tmp_path / "driver-switch.lock") as lock:
                try:
                    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError:
                    locked.append(True)
            assert data == (ORIN / "camera_timestamps.py").read_bytes() and uploaded == [UVCKEEP]
        if remote.endswith("cat > ~/rl/.uvckeep.so"):
            uploaded.append(data)
        return done(b"declared=\n" if remote.startswith("echo declared=") else b"")

    monkeypatch.setattr(robot.login, "ssh", ssh)
    facts = dict(power_mode="0000", camera_timestamps="vendor")
    (tmp_path / "rollout").write_text("waiting: in use\n")
    assert orin.orin_payloads.place(robot, "KEY", **facts)[1] == "the camera timestamps start with the robot's maintenance"
    assert not [line for line in sent if line.startswith("python3")]
    (tmp_path / "rollout").write_text("allowed\n")
    assert orin.orin_payloads.place(robot, "KEY", **facts)[1] is None
    assert "python3 - rlark_head_color_depth.yaml uvckeep" in sent and locked == [True]
    sent.clear()
    robot.uvckeep = b""  # headStreamKeeper off
    orin.orin_payloads.place(robot, "KEY", **facts)
    assert "python3 - rlark_head_color_depth.yaml" in sent and len(uploaded) == 1
    sent.clear()
    facts["camera_timestamps"] = "patched"
    orin.orin_payloads.place(robot, "KEY", **facts)
    assert not [line for line in sent if line.startswith("python3")]


@pytest.mark.parametrize("head, fact, state", [
    ("rlark_head_color_depth.yaml", "48735b628473ba1200b183bbd16cea1a head_depth_camera.yaml 640x360", "vendor"),
    ("rlark_head_color_depth.yaml", "935c88b5fbfa5d2902a1b360e05b0c63 rlark_head_color_depth.yaml 1280x720 " + UVCKEEP_MD5, "patched"),
    # Depth asked and the head on the vendor's file, which is color-only UVC on some robots; or on color.
    ("rlark_head_color_depth.yaml", "935c88b5fbfa5d2902a1b360e05b0c63 head_depth_camera.yaml 1280x720 " + UVCKEEP_MD5, "vendor"),
    ("rlark_head_color_depth.yaml", "935c88b5fbfa5d2902a1b360e05b0c63 head_depth_camera_color.yaml 1280x720 " + UVCKEEP_MD5, "vendor"),
    ("head_depth_camera_color.yaml", "935c88b5fbfa5d2902a1b360e05b0c63 rlark_head_color_depth.yaml 1280x720 " + UVCKEEP_MD5, "vendor"),  # color asked
    ("head_depth_camera_color.yaml", "935c88b5fbfa5d2902a1b360e05b0c63 head_depth_camera_color.yaml 1280x720 " + UVCKEEP_MD5, "patched"),
    # The wrists at the vendor's 640x360, or a robot patched before the wrists' size (no size known).
    ("rlark_head_color_depth.yaml", "935c88b5fbfa5d2902a1b360e05b0c63 rlark_head_color_depth.yaml 640x360 " + UVCKEEP_MD5, "vendor"),
    ("rlark_head_color_depth.yaml", "935c88b5fbfa5d2902a1b360e05b0c63 rlark_head_color_depth.yaml", "vendor"),
    # Without the stream keeper, or with another version of it.
    ("rlark_head_color_depth.yaml", "935c88b5fbfa5d2902a1b360e05b0c63 rlark_head_color_depth.yaml 1280x720", "vendor"),
    ("rlark_head_color_depth.yaml", "935c88b5fbfa5d2902a1b360e05b0c63 rlark_head_color_depth.yaml 1280x720 00ff", "vendor"),
    ("rlark_head_color_depth.yaml", "00ff head_depth_camera.yaml 640x360", "unknown library 00ff"),
])
def test_the_orin_says_which_camera_library_it_runs(tmp_path, monkeypatch, head, fact, state):
    robot = make_orin(tmp_path, monkeypatch, head=head)
    there = dict(unit="", active="", forwarding="", addresses="", camera="", camera_library=fact)
    monkeypatch.setattr(robot.login, "ssh", lambda key, remote, data=b"", password=False: done(
        orin_facts(**there) if remote.startswith("python3 - ") else b""))
    monkeypatch.setattr(robot.login, "sudo", lambda key, remote: done())
    assert orin.orin_host.keep_host(robot, "KEY")[1]["camera_timestamps"] == state


def test_the_orin_is_patched_without_the_stream_keeper_where_it_is_off():
    fact = "935c88b5fbfa5d2902a1b360e05b0c63 rlark_head_color_depth.yaml 1280x720"
    state = orin.orin_host.camera_files_state
    assert state(fact, "rlark_head_color_depth.yaml", b"") == "patched"
    assert state(fact + " " + UVCKEEP_MD5, "rlark_head_color_depth.yaml", b"") == "vendor"  # still loaded


@pytest.mark.parametrize("fact, restarted", [
    ("unregistered 3600 90000", True),  # running, but unknown to a master that restarted after it
    ("unregistered -1 900", True),  # gone, and the vendor's autostart long past
    ("unregistered 20 90000", False),  # just started: given time to register
    ("unregistered -1 120", False),  # the Orin just booted: the vendor's autostart starts it
    ("registered 3600 90000", False),
    ("unreached -1 90000", False),  # no master to register with
])
def test_the_vendors_accessory_monitor_is_started_again_when_the_master_does_not_know_it(tmp_path, monkeypatch, fact, restarted):
    robot = make_orin(tmp_path, monkeypatch)
    there = dict(unit="", active="", forwarding="", addresses="", camera="",
                 **dict(zip(("accessory_monitor", "accessory_monitor_age", "uptime"), fact.split())))
    sent = []
    monkeypatch.setattr(robot.login, "ssh", lambda key, remote, data=b"", password=False: sent.append(remote) or done(
        orin_facts(**there) if remote.startswith("python3 - ") else b""))
    monkeypatch.setattr(robot.login, "sudo", lambda key, remote: done())
    orin.orin_host.keep_host(robot, "KEY")
    started = [remote for remote in sent if remote == "sh -s accessory_monitor 192.168.0.11 192.168.0.10"]
    assert bool(started) == restarted


def test_the_vendors_accessory_monitor_is_ended_and_started_with_the_vendors_environment(tmp_path):
    (tmp_path / "astribot_workspace/astribot_scripts").mkdir(parents=True)
    log = tmp_path / "monitor.log"
    for name, body in (("pkill", 'echo "$*" > $HOME/ended'), ("setsid", "env; pwd; echo \"$*\"")):
        (tmp_path / name).write_text("#!/bin/sh\n%s\n" % body)
        (tmp_path / name).chmod(0o755)
    script = (ORIN / "remote/start_vendor.sh").read_text().replace("/tmp/s1u-accessory-monitor.log", str(log))
    subprocess.run(["sh", "-s", "accessory_monitor", "192.168.0.11", "192.168.0.10"], input=script + "wait\n", text=True, check=True,
                   env={"PATH": "%s:/usr/bin:/bin" % tmp_path, "HOME": str(tmp_path)})
    said = log.read_text().splitlines()
    assert {"ROS_MASTER_URI=http://192.168.0.10:11311", "ROS_IP=192.168.0.11", "ROS_HOSTNAME=192.168.0.11", "ASTRIBOT_ROS=1",
            "ASTRIBOT_CAMERA_INSTALL_PATH=%s/astribot_workspace/astribot_device_driver/astribot_camera_abs" % tmp_path,
            "%s/astribot_workspace/astribot_scripts" % tmp_path} <= set(said)
    assert said[-1] == "bash -c source /opt/ros/noetic/setup.sh; exec python3 acc_system_monitor.py"
    assert (tmp_path / "ended").read_text() == "-f ^python3 .*acc_system_monitor.py\n"


def test_the_vendors_camera_library_is_patched_kept_and_restored(tmp_path, monkeypatch):
    import camera_timestamps as patch
    monkeypatch.setattr(patch, "LIBRARY", tmp_path / "lib.so")
    monkeypatch.setattr(patch, "CONFIG", tmp_path / "camera_config.yaml")
    monkeypatch.setattr(patch, "KEPT", tmp_path / "kept")
    monkeypatch.setattr(patch, "WRITTEN", tmp_path / "kept/written.json")
    monkeypatch.setattr(patch, "STOP", tmp_path / "debug_stop_camera.sh")
    monkeypatch.setenv("HOME", str(tmp_path))

    def restore():
        monkeypatch.setattr(sys, "argv", ["-", patch.changed_files()])
        runpy.run_path(str(ORIN / "remote/restore_camera_files.py"))

    stopped = []
    monkeypatch.setattr(patch, "stop", lambda: stopped.append(True))
    monkeypatch.setattr(patch.subprocess, "run", lambda *arguments, **options: None)
    started = []
    monkeypatch.setattr(patch.subprocess, "Popen", lambda command, **options: started.append(command))
    # A build: the receive-time call at 0x100, the code segment ending at 0x1f0 and zero padding after it.
    vendor = bytearray(0x400)
    struct.pack_into("<QQ", vendor, 0x60, 0x1f0, 0x1f0)
    vendor[0x100:0x108] = patch.CALL
    patched = bytearray(vendor)
    struct.pack_into("<QQ", patched, 0x60, 0x200 + len(patch.ROUTINE), 0x200 + len(patch.ROUTINE))
    patched[0x100:0x108] = bytes.fromhex("40000094000080d2")  # bl 0x200; mov x0, #0
    patched[0x200:0x200 + len(patch.ROUTINE)] = patch.ROUTINE
    monkeypatch.setattr(patch, "BUILDS", {hashlib.md5(vendor).hexdigest(): (0x100, 0x200, hashlib.md5(patched).hexdigest())})
    monkeypatch.setattr(patch, "PATCHED", {hashlib.md5(patched).hexdigest()})
    # The vendor's camera list as on a robot: the wrists' color and depth entries, a commented-out old one, the head.
    wrist_entries = "".join('  - id: %d\n    location: "%s_wrist_rgbd_%s"\n    config_file: "%s_hand_camera_%s.yaml"\n' % (
        number, side, kind, side, kind) for number, side, kind in [(4, "left", "color"), (5, "left", "depth"),
                                                                   (6, "right", "color"), (7, "right", "depth")])
    config = ("camera_config_list:\n" + wrist_entries + '  #- id: 5\n  #  config_file: "right_hand_camera.yaml"\n'
              '  - id: 9\n    config_file: "head_depth_camera.yaml"\n#  config_file: "head_depth_camera_depth.yaml"\n')
    patch.LIBRARY.write_bytes(vendor)
    patch.CONFIG.write_text(config)
    own = tmp_path / "per_camera_config" / patch.HEAD_SDK
    (tmp_path / "vendor_camera_config").mkdir()
    own.parent.mkdir()
    # The vendor's wrist color files, D405 settings and start-script camera parameters, each as on a robot.
    wrists = {name: 'Location: "Left_Hand"\nFps: 30\nResolution: \n    color: [640, 360]\n' for name in patch.WRIST_FILES}
    for name, text in wrists.items():
        (tmp_path / name).write_text(text)
    d405 = "HardwareParam:\n  Brightness: 64.0\n  Sharpness: 100.0\n"
    (tmp_path / patch.D405).write_text(d405)
    monkeypatch.setattr(patch, "PARAMETERS", [tmp_path / "parameter_low.json", tmp_path / "parameter_high.json"])
    monkeypatch.setattr(patch, "STARTS", [tmp_path / "debug_low_camera.sh", tmp_path / "debug_high_camera.sh"])
    monkeypatch.setattr(patch, "UPLOADED", tmp_path / ".uvckeep.so")
    monkeypatch.setattr(patch, "UVCKEEP", tmp_path / "kept/uvckeep.so")
    patch.UPLOADED.write_bytes(b"keeper 1")
    vendor_start = "#!/bin/bash\n\nbash sdk_run_ros1.sh\n"
    for path in patch.STARTS:
        path.write_text(vendor_start)
        path.chmod(0o755)
    # FILES as the module makes it, from the paths above.
    monkeypatch.setattr(patch, "FILES", {patch.LIBRARY: "libastribot_camera_lib.vendor.so", patch.CONFIG: "camera_config.vendor.yaml",
                                         **{tmp_path / name: name.replace("/", ".") for name in [*patch.WRIST_FILES, patch.D405]},
                                         **{path: "camera_params." + path.name for path in patch.PARAMETERS},
                                         **{path: path.name for path in patch.STARTS}})
    vendor_parameters = '{\n\t"head_width" : 1280,\n\t"wrist_height" : 360,\n\t"wrist_width" : 640\n}\n'
    for path in patch.PARAMETERS:
        path.write_text(vendor_parameters)
    # The wrists' color at 1280x720 in their files and the start scripts' parameters, their depth out of the list, and
    # the D405 not sharpening.
    no_wrist_depth = "".join(line for line in wrist_entries.splitlines(True)[:3] + wrist_entries.splitlines(True)[6:9])
    patch.apply("head_depth_camera_color.yaml", "uvckeep")
    assert patch.LIBRARY.read_bytes() == patched and patch.CONFIG.read_text() == config.replace(
        '"head_depth_camera.yaml"', '"head_depth_camera_color.yaml"').replace(wrist_entries, no_wrist_depth)
    assert all((tmp_path / name).read_text() == text.replace("[640, 360]", "[1280, 720]") for name, text in wrists.items())
    assert all(json.loads(path.read_text()) == {"head_width": 1280, "wrist_height": 720, "wrist_width": 1280}
               for path in patch.PARAMETERS)
    assert (tmp_path / patch.D405).read_text() == d405.replace("100.0", "0.0")
    # The stream keeper loaded by the start scripts, which stay programs.
    assert all(path.read_text() == "#!/bin/bash\nexport LD_PRELOAD=%s\n\nbash sdk_run_ros1.sh\n" % patch.UVCKEEP
               and path.stat().st_mode & 0o777 == 0o755 for path in patch.STARTS)
    # Another version comes as another file: the running driver keeps the one it mapped.
    mapped = patch.UVCKEEP.open("rb")
    patch.UPLOADED.write_bytes(b"keeper 2")
    # The driver stopped and the head reset before the files change; nothing here starts it (the camera container does).
    assert stopped == [True] and not started
    # Again, depth on: the vendor's files kept once, the head on our color and depth file, the wrists the same.
    patch.apply(patch.HEAD_SDK, "uvckeep")
    assert patch.LIBRARY.read_bytes() == patched and patch.CONFIG.read_text() == config.replace(
        '"head_depth_camera.yaml"', '"rlark_head_color_depth.yaml"').replace(wrist_entries, no_wrist_depth)
    assert stopped == [True, True]
    assert mapped.read() == b"keeper 1" and patch.UVCKEEP.read_bytes() == b"keeper 2"
    assert all(path.read_text().count("LD_PRELOAD") == 1 for path in patch.STARTS)
    assert all((tmp_path / name).read_text() == text.replace("[640, 360]", "[1280, 720]") for name, text in wrists.items())
    assert (patch.KEPT / "vendor_camera_config.realsense_D405.yaml").read_text() == d405
    assert (patch.KEPT / "camera_params.parameter_low.json").read_text() == vendor_parameters
    assert "CameraType: 3" in own.read_text()
    # Cut short before written.json said that the preload line is ours.
    patch.WRITTEN.unlink()
    for path in patch.STARTS:
        (patch.KEPT / path.name).unlink()
    patch.apply(patch.HEAD_SDK, "uvckeep")
    assert all(path.read_text().count("LD_PRELOAD") == 1 for path in patch.STARTS)
    patch.apply(patch.HEAD_SDK)  # the stream keeper off: the vendor's start scripts
    assert all(path.read_text() == vendor_start and path.stat().st_mode & 0o777 == 0o755 for path in patch.STARTS)
    patch.apply(patch.HEAD_SDK, "uvckeep")
    assert all(path.read_text().count("LD_PRELOAD") == 1 for path in patch.STARTS)
    assert (patch.KEPT / "libastribot_camera_lib.vendor.so").read_bytes() == vendor
    assert (patch.KEPT / "camera_config.vendor.yaml").read_text() == config
    restore()
    assert patch.LIBRARY.read_bytes() == vendor and patch.CONFIG.read_text() == config and not started
    assert not own.exists() and (tmp_path / patch.D405).read_text() == d405
    assert not patch.UVCKEEP.exists() and all(
        path.read_text() == vendor_start and path.stat().st_mode & 0o777 == 0o755 for path in patch.STARTS)
    assert all((tmp_path / name).read_text() == text for name, text in wrists.items())
    assert all(path.read_text() == vendor_parameters for path in patch.PARAMETERS)
    # The vendor's next version, installed over the patched one: its files are the originals from then on, one it did
    # not touch keeps the original there is, and neither is taken for the other when they are put back.
    patch.apply(patch.HEAD_SDK)
    newer = bytearray(vendor)
    newer[-1] = 1
    newer_patched = bytearray(patched)
    newer_patched[-1] = 1
    monkeypatch.setattr(patch, "BUILDS", {**patch.BUILDS, hashlib.md5(newer).hexdigest(): (0x100, 0x200, hashlib.md5(newer_patched).hexdigest())})
    monkeypatch.setattr(patch, "PATCHED", {*patch.PATCHED, hashlib.md5(newer_patched).hexdigest()})
    patch.LIBRARY.write_bytes(newer)
    (tmp_path / patch.D405).write_text(d405 + "  Gain: 1\n")
    patch.apply(patch.HEAD_SDK)
    assert patch.LIBRARY.read_bytes() == newer_patched and (tmp_path / patch.D405).read_text().endswith("Sharpness: 0.0\n  Gain: 1\n")
    assert (patch.KEPT / "libastribot_camera_lib.vendor.so").read_bytes() == newer
    assert (patch.KEPT / "camera_config.vendor.yaml").read_text() == config
    patch.CONFIG.write_text(config + "# newer\n")
    restore()
    assert patch.LIBRARY.read_bytes() == newer and patch.CONFIG.read_text() == config + "# newer\n"
    assert (tmp_path / patch.D405).read_text() == d405 + "  Gain: 1\n"
    patch.CONFIG.write_text(config)
    # A release the table does not know, or one laid out otherwise than its build says: left as it is.
    patch.LIBRARY.write_bytes(b"other")
    with pytest.raises(SystemExit):
        patch.apply(patch.HEAD_SDK)
    assert patch.LIBRARY.read_bytes() == b"other" and patch.CONFIG.read_text() == config
    moved = bytearray(vendor)
    moved[0x100:0x108] = bytes(8)
    monkeypatch.setattr(patch, "BUILDS", {hashlib.md5(moved).hexdigest(): (0x100, 0x200, "")})
    patch.LIBRARY.write_bytes(moved)
    with pytest.raises(SystemExit):
        patch.apply(patch.HEAD_SDK)
    assert patch.LIBRARY.read_bytes() == moved

def test_robot_ssh_ends_well_on_a_site_without_robots(tmp_path):
    (tmp_path / "bin").mkdir()
    (tmp_path / "bin/rlarkctl").write_text("#!/bin/sh\necho \"$*\" >> %s/calls\n[ \"$1\" != machine ] || echo '[]'\n" % tmp_path)
    (tmp_path / "bin/rlarkctl").chmod(0o755)
    (tmp_path / ".ssh").mkdir()
    said = subprocess.run(["bash", str(HERE / "robot_ssh.sh"), "desk"], capture_output=True, text=True, stdin=subprocess.DEVNULL,
                          env={"PATH": "%s/bin:/usr/bin:/bin" % tmp_path, "HOME": str(tmp_path)})
    assert (said.returncode, said.stdout, said.stderr) == (0, "", "")
    assert "sshkey add desk" in (tmp_path / "calls").read_text()
    assert (tmp_path / ".ssh/config").read_text() == "Include %s/.ssh/rlark/config\n" % tmp_path
