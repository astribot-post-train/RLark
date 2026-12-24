import assert from "node:assert/strict";
import test from "node:test";
import { machineLANAddresses } from "../dist/test/astribot/lib/machineLAN.js";
import { clusterNodeKey } from "../dist/test/astribot/lib/stationKeys.js";

const seen = "2026-12-02T12:45:40Z";
const older = {
  phase: "Joined",
  cluster_id: "dongguan",
  node_name: "s1u-322",
  address: "192.168.60.26",
  last_seen: "2026-12-02T11:40:00Z",
  holder: "rlark",
};
const routed = {
  ...older,
  address: "192.168.61.17",
  last_seen: seen,
  holder: undefined,
};
const key = clusterNodeKey("dongguan", "s1u-322");

test("a newer joined scan supplies its routed LAN address without a holder or MAC", () => {
  const otherCluster = {
    ...routed,
    cluster_id: "other",
    address: "192.168.80.11",
  };
  assert.deepEqual(machineLANAddresses([routed, otherCluster, older]), {
    [key]: routed.address,
    [clusterNodeKey("other", "s1u-322")]: otherCluster.address,
  });
});

test("conflicting scans at the same time do not show an arbitrary IP", () => {
  const conflicting = { ...routed, address: "192.168.61.19" };
  assert.equal(
    machineLANAddresses([older, routed, conflicting])[key],
    undefined,
  );
  assert.equal(
    machineLANAddresses([conflicting, routed, older])[key],
    undefined,
  );
  assert.equal(
    machineLANAddresses([
      conflicting,
      routed,
      {
        ...routed,
        last_seen: "2026-12-02T12:46:40Z",
      },
    ])[key],
    routed.address,
  );
});

test("a linked admitted machine contributes only with a verified identity", () => {
  const admitted = { ...routed, phase: "Admitted" };
  assert.equal(machineLANAddresses([older, admitted])[key], older.address);
  assert.equal(
    machineLANAddresses([older, { ...admitted, identity_verified: "True" }])[
      key
    ],
    routed.address,
  );
});

test("unverified admissions, failed identities, missing cluster and invalid times are ignored", () => {
  assert.deepEqual(
    machineLANAddresses([
      { ...routed, phase: "Admitted" },
      { ...routed, identity_verified: "False" },
      { ...routed, cluster_id: undefined },
      { ...routed, last_seen: "unknown" },
    ]),
    {},
  );
});
