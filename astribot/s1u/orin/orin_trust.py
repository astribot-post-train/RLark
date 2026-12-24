"""Which Orin this robot trusts (orin.py): its ssh host key and hardware serial, on the robot's Node."""
import json
import os
import time
from pathlib import Path

import kube

# The trusted host key and serial as the Node last had them (public), on the robot's disk in a directory of root's:
# this container runs as root without any capability and writes only what root owns.
KEPT = "/state/orin_trust.json"
HOST_KEY, TRUST, CONFIRM = ("s1u.rlark.io/orin-host-key", "s1u.rlark.io/orin-host-key-trust",
                            "s1u.rlark.io/orin-host-key-confirm")
# The fingerprint of the host key RLark gave the Orin when the robot joined
# (astribot/station/controller/entry_host_key.go).
ROTATED = "rlark.io/entry-host-key"
SERIAL = "s1u.rlark.io/orin-serial"


class Trust:
    def __init__(self):
        self.serial = None  # the Orin's hardware serial as the Node records it
        self.kept = None  # the Node's record of the Orin as last written to KEPT
        self.confirm = None  # the fingerprint a person confirmed on the Node
        self.rotated = None  # the fingerprint of the key RLark gave the Orin, as the Node says

    @property
    def key(self):
        """The trusted host key as last read, without asking the Node again; None before the first."""
        return self.kept["key"] if self.kept else None

    def known(self):
        """(the trusted host key, the record of its trust), each None before the first."""
        # The Node is the record. Its last reading stays on the robot's disk for the time the cluster is away: the
        # x86's uplink is this Orin, and it is then that the Orin must still be kept.
        try:
            annotations = kube.node_metadata().get("annotations", {})
        except OSError:
            if not os.path.exists(KEPT):
                raise
            self.kept = json.loads(Path(KEPT).read_text())
        else:
            self.confirm, self.rotated = annotations.get(CONFIRM), annotations.get(ROTATED)
            self.keep(dict(key=annotations.get(HOST_KEY), trust=json.loads(annotations.get(TRUST, "null")),
                           serial=annotations.get(SERIAL)))
        self.serial = self.kept["serial"]
        return self.kept["key"], self.kept["trust"]

    def keep(self, record):
        """The Node's record of the Orin on the robot's disk too, for the passes while the cluster is away."""
        if record != self.kept:
            try:
                kube.replace(KEPT, json.dumps(record))
            except OSError as error:
                print("The Orin's record is not kept on the robot (no pass while the cluster is away): %s" % error,
                      flush=True)
        self.kept = record

    def accept(self, key, fingerprint, how):
        """The Orin's host key from now on, with who trusted it and when on the Node and as an Event."""
        record = dict(fingerprint=fingerprint, at=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), how=how)
        kube.patch_node(dict(annotations={HOST_KEY: key, TRUST: json.dumps(record), CONFIRM: None}))
        # The robot's copy follows at once: a pass while the cluster is away must not hold the earlier key.
        self.keep(dict(key=key, trust=record, serial=self.serial))
        kube.event("s1u-orin", "OrinHostKeyTrusted", "the Orin's ssh host key %s trusted (%s)" % (fingerprint, how))
        return record

    def record_serial(self, serial):
        """Which Orin this is (the ssh host key is the vendor image's, the same on every Orin)."""
        if not serial or serial == self.serial:
            return
        if self.serial:
            kube.event("s1u-orin", "OrinReplaced", "another Orin answers (%s, was %s)" % (serial, self.serial))
        kube.patch_node(dict(annotations={SERIAL: serial}))
        self.serial = serial

    def forget(self):
        kube.patch_node(dict(annotations={HOST_KEY: None, TRUST: None, SERIAL: None}))
        Path(KEPT).unlink(missing_ok=True)
