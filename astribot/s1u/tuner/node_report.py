"""What the node tuner publishes on this robot's Node: the node profile's state, the node's conformance (node_spec.py),
rollout, maintenance, body, images, ssh keys and self-check."""
import json
import os

import kube
import node_host
import node_spec
from maintenance import MAINTENANCE, paused
from restart_request import operator_labels

STATE, REPORT = "rlark.io/node-profile-state", "rlark.io/node-profile-report"
INSTALL_SPEC, INSTALL_STATE = "rlark.io/node-install-spec", "rlark.io/node-install-state"
BOOT = "rlark.io/boot-report"
# Where the robot is with the image it runs, {"change": the image, "state": done | acting | paused | failed, "since",
# "why"}; the label repeats the state.
ROLLOUT, ROLLOUT_STATE = "rlark.io/rollout", "rlark.io/rollout-state"
MAINTENANCE_STATE = "rlark.io/maintenance-state"
SERIAL, PARAMETERS = "rlark.io/body-serial", "s1u.rlark.io/body-parameters"
# The images this robot's Pod runs (RLark's and the device layer's), for the console's card.
IMAGES = "rlark.io/images"
SELF_CHECK_STATE, SELF_CHECK = "rlark.io/self-check-state", "rlark.io/self-check"
# What this x86 is known by (node_profile.sh ssh-keys) for the console's SSH key page and people's known_hosts.
SSH_KEYS = "rlark.io/ssh-keys"


def publish(value, report, labels={}, *, expected_node=None, **annotations):
    """The state on this Pod's Node, through the API server with the Pod's service account, with how long the
    host's last boot took (boot_report.py: seconds from the power button to each milestone)."""
    boot = node_host.read_json(f"{node_host.HOST}/boot_report.json")
    metadata = {"labels": dict(labels, **{STATE: value}), "annotations": {
        REPORT: report[:1000], BOOT: json.dumps(boot.get("seconds_from_power_button", {})), **annotations}}
    if expected_node is not None:  # the precondition of an operator's one-shot restart
        metadata.update(uid=expected_node["uid"], resourceVersion=expected_node["resourceVersion"])
    kube.patch_node(metadata)


def self_check():
    """(label value, annotation) of the robot's self-check as its device layer left it on the host."""
    try:
        result = json.load(open(f"{node_host.HOST}/self-check.json"))
    except (OSError, ValueError):  # none yet (a robot that just joined, or booted), or being written
        return "pending", "{}"
    failed = [item for item in result["items"] if not item["ok"]]

    def report(cut):
        return json.dumps(dict(round=result["round"], checked_at=result["checked_at"], failed=[
            dict(name=item["name"], detail=item["detail"][:cut]) for item in failed]), ensure_ascii=False)

    # Each detail cut to the one length at which the whole, still JSON, has at most 2000 characters.
    return result["state"], next(text for text in map(report, range(2000, -1, -10)) if len(text) <= 2000)


def maintenance_report(seen, work, step):
    if not work:
        return {}
    before = json.loads(seen.annotations.get(MAINTENANCE, "{}"))
    same = (before.get("of"), before.get("state")) == (work.of, step.where)
    report = dict(kind=work.kind, of=work.of, state=step.where, why=step.why, change=os.environ["S1U_IMAGE"],
                  since=before["since"] if same else seen.now)
    return dict(report, retry=step.retry) if step.retry else report


def rollout_report(seen, step):
    """Where the robot is with the image it runs."""
    change, before = os.environ["S1U_IMAGE"], json.loads(seen.annotations.get(ROLLOUT, "{}"))
    if seen.value == "ok" and seen.labels.get(node_spec.ORIN) in ("ok", "time_chain_down") and step.where == "none":
        stage, why = "done", ""
    elif step.where == "failed":
        stage, why = "failed", step.why
    else:
        stage, why = "paused" if paused() else "acting", paused()
    same = (before.get("change"), before.get("state")) == (change, stage)
    return dict(change=change, state=stage, why=why, since=before["since"] if same else seen.now)


def node_report(seen, work, step, expired_operator, facts):
    """(labels, annotations) to publish on this Node for conformance, rollout, maintenance, self-check and operator
    state."""
    rollout = rollout_report(seen, step)
    failing, marks = node_spec.conformance(facts, seen.labels, seen.annotations, seen.value, seen.source)
    checked, self_checked = self_check()
    record = facts["record"]
    annotations = dict(marks, **{
        SERIAL: record["body serial"], PARAMETERS: record["body parameters"],
        node_spec.SPEC: seen.profile, node_spec.FACTS: json.dumps(facts, sort_keys=True),
        node_spec.REPORT: "; ".join(failing)[:2000], SSH_KEYS: node_host.host("ssh-keys", quiet=True)[1].strip(),
        ROLLOUT: json.dumps(rollout), MAINTENANCE: json.dumps(maintenance_report(seen, work, step)),
        IMAGES: json.dumps(dict(robot=os.environ["S1U_IMAGE"], device=os.environ["S1U_DEVICE_IMAGE"])),
        SELF_CHECK: self_checked})
    # The installer's declaration, from its own record on the host ("<package>.<digest>"), where the Node lacks it.
    installed = record["installed from"]
    if INSTALL_SPEC not in seen.annotations and not installed.startswith(".") and not installed.endswith("."):
        annotations.update({INSTALL_SPEC: installed, INSTALL_STATE: "ok"})
    if seen.records[seen.request_record]:
        annotations[seen.request_record] = json.dumps(seen.records[seen.request_record])
    labels = {node_spec.CONFORMANCE: "not-ok" if failing else "ok", ROLLOUT_STATE: rollout["state"],
              SELF_CHECK_STATE: checked, MAINTENANCE_STATE: step.where}
    if not seen.metadata.get("deletionTimestamp"):
        labels.update(operator_labels(seen, expired_operator))
    return labels, annotations
