import type { CRDNode } from "../../types";
import type { StationItem } from "../api";

// The site nodes and the Nodes they stand for share the key "<namespace>/<name>".
export function keyOf({ metadata }: { metadata: Pick<CRDNode["metadata"], "namespace" | "name"> }): string {
  return `${metadata.namespace ?? ""}/${metadata.name}`;
}

// A choice is of the machine: a new Node under the same name is not chosen.
export function selectionKey(item: StationItem) {
  return `${keyOf(item)}/${item.spec.nodeUID}`;
}

// What the Gateway keys by cluster (site nodes, admissions, machines, removals) is found by the cluster's ID and the
// node's name; a station of no known cluster has no such entry.
export function clusterNodeKey(clusterID: string | undefined, nodeName: string) {
  return `${clusterID}/${nodeName}`;
}

export function indexNodes(nodes: CRDNode[]) {
  return Object.fromEntries(nodes.map((node) => [keyOf(node), node]));
}
