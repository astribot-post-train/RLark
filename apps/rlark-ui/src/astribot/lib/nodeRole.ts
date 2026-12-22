import type { CRDNode } from "../../types";

const CONTROL_PLANE_ROLE_LABELS = [
  "node-role.kubernetes.io/control-plane",
  "node-role.kubernetes.io/master",
];

export function isControlPlaneLabels(labels: Record<string, string> | undefined): boolean {
  if (!labels) return false;
  const kubernetesRole = labels["kubernetes.io/role"];
  return (
    CONTROL_PLANE_ROLE_LABELS.some((label) => label in labels) ||
    kubernetesRole === "master" ||
    kubernetesRole === "control-plane"
  );
}

function hasRLinfDevice(node: CRDNode): boolean {
  return Object.entries({ ...node.status?.capacity, ...node.status?.allocatable }).some(
    ([name, value]) =>
      Number.parseFloat(value) > 0 &&
      (name === "rlinf.io/device" || name.startsWith("rlinf.io/device-")),
  );
}

// Whether a Node whose Agent has not reported its labels yet is shown as a Worker: by its category (a GPU makes it a
// cloud node) or its RLinf devices, and a control-plane node only when its management Node is marked enabled.
export function isUnreportedWorkerNode(node: CRDNode, categorized: boolean): boolean {
  const labels = node.metadata.labels ?? {};
  if (isControlPlaneLabels(labels) && labels["rlark.io/enabled"] !== "true") return false;
  return categorized || hasRLinfDevice(node);
}
