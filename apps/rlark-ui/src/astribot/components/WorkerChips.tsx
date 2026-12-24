import type { ReactNode } from "react";
import type { ClusterSummary, CRDNode } from "../../types";
import { clusterLabel, workerNodeLabel } from "../lib/displayName";
import { RealName } from "./NodeName";

// What a Job's workers are named by: the clusters, and the Nodes its Pods run on once read.
export interface WorkerNames {
  clusters: ClusterSummary[];
  nodes: CRDNode[];
}

// The cluster and the node of a Job's worker, under the names the console shows; the key a chip opens is its title.
function WorkerChip({ name, label, onOpen }: { name?: string; label: ReactNode; onOpen?: (name: string) => void }) {
  const text = <span className="worker-link-label">{label || "—"}</span>;
  if (!onOpen || !name || name === "—") return <span className="worker-chip" title={name || "—"}>{text}</span>;
  return (
    <button type="button" className="worker-chip worker-chip-link" onClick={() => onOpen(name)} title={name}>
      {text}
    </button>
  );
}

export function WorkerClusterChip({
  cluster,
  names,
  onSelectCluster,
}: {
  cluster?: string;
  names: WorkerNames;
  onSelectCluster?: (id: string) => void;
}) {
  const label = clusterLabel(names.clusters, cluster ?? "");
  return <WorkerChip name={cluster} label={label && <RealName label={label} name={cluster} />} onOpen={onSelectCluster} />;
}

export function WorkerNodeChip({
  worker,
  names,
  onSelectNode,
}: {
  worker: { node: string; cluster?: string };
  names: WorkerNames;
  onSelectNode?: (name: string) => void;
}) {
  // A worker without a Pod yet can list several nodes, which no single page shows.
  const onOpen = worker.node.includes(",") ? undefined : onSelectNode;
  return <WorkerChip name={worker.node} label={workerNodeLabel(names.nodes, worker)} onOpen={onOpen} />;
}
