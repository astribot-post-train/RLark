import type { CRDNode } from "../../types.js";
import { nodePrimaryAddress } from "./nodeNetwork.js";
import { getNodeAllLabels } from "../../utils/nodeVisibility.js";
import { isControlPlaneLabels } from "./nodeRole.js";

export interface ControlPlaneNode {
  name: string;
  displayName?: string;
  address: string;
}

// The control-plane nodes of a cluster (its agent namespace), with the
// address its Node reports first (InternalIP). None: a managed control plane
// (Kingsoft KCE), whose nodes RLark does not see.
export function controlPlanesOf(
  nodes: CRDNode[],
  namespace: string,
): ControlPlaneNode[] {
  return nodes
    .filter(
      (node) =>
        node.metadata.namespace === namespace &&
        isControlPlaneLabels(getNodeAllLabels(node)),
    )
    .map((node) => ({
      name: node.metadata.name,
      displayName: node.spec.displayName,
      address: nodePrimaryAddress(node),
    }))
    .sort((a, b) => a.name.localeCompare(b.name));
}
