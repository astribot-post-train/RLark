import test from "node:test";
import assert from "node:assert/strict";
import { isBusinessWorkerNode } from "../dist/test/utils/nodeVisibility.js";

test("the enabled marker alone makes a node a worker, whatever its Kubernetes role", () => {
  const node = (labels, observedNodeLabels) => ({
    metadata: { name: "gpu", labels },
    status: { allocatable: { "nvidia.com/gpu": "8" }, observedNodeLabels },
  });
  const enabled = { "rlark.io/enabled": "true" };
  assert.equal(isBusinessWorkerNode(node(enabled, { ...enabled, "node-role.kubernetes.io/control-plane": "" })), true);
  assert.equal(isBusinessWorkerNode(node({ "rlark.io/node-category": "cloud" }, {})), false);
  // What the agent saw on the Kubernetes Node counts, not the copy on the management Node.
  assert.equal(isBusinessWorkerNode(node(enabled, { "rlark.io/enabled": "false" })), false);
  assert.equal(isBusinessWorkerNode(node(enabled, {})), false);
});

test("a cluster's control plane is the node its Kubernetes role says, with its InternalIP", async () => {
  const { isControlPlaneLabels } = await import("../dist/test/astribot/lib/nodeRole.js");
  const { controlPlanesOf } = await import("../dist/test/astribot/lib/controlPlanes.js");
  const node = (name, namespace, labels, addresses) => ({ metadata: { name, namespace }, spec: {}, status: { addresses, observedNodeLabels: labels } });
  const nodes = [
    node("cailiang", "rlark-local-dev-gpu", { "node-role.kubernetes.io/control-plane": "" }, [{ type: "Hostname", address: "cailiang" }, { type: "InternalIP", address: "10.11.14.128" }]),
    node("wendychen", "rlark-local-dev-gpu", {}, [{ type: "InternalIP", address: "10.11.14.135" }]),
    node("alexfu", "rlark-robot-s1u-01", { "node-role.kubernetes.io/control-plane": "" }, [{ type: "InternalIP", address: "10.254.240.5" }]),
    node("10-0-2-196", "managed", {}, []),
  ];
  assert.deepEqual(controlPlanesOf(nodes, "rlark-local-dev-gpu"), [{ name: "cailiang", displayName: undefined, address: "10.11.14.128" }]);
  assert.deepEqual(controlPlanesOf(nodes, "managed"), []);
  assert.equal(isControlPlaneLabels({ "kubernetes.io/hostname": "wendychen" }), false);
  assert.equal(isControlPlaneLabels({ "node-role.kubernetes.io/control-plane": "" }), true);
  assert.equal(isControlPlaneLabels(undefined), false);
});
