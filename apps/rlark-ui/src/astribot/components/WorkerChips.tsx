import type { ReactNode } from "react";
import type { ClusterSummary, CRDNode } from "../../types";
import { clusterLabel, workerNodeLabel } from "../lib/displayName";
import { RealName } from "./NodeName";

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
  clusters,
  onSelectCluster,
}: {
  cluster?: string;
  clusters: ClusterSummary[];
  onSelectCluster?: (id: string) => void;
}) {
  const label = clusterLabel(clusters, cluster ?? "");
  return <WorkerChip name={cluster} label={label && <RealName label={label} name={cluster} />} onOpen={onSelectCluster} />;
}

export function WorkerNodeChip({
  worker,
  nodes,
  onSelectNode,
}: {
  worker: { node: string; cluster?: string };
  nodes: CRDNode[];
  onSelectNode?: (name: string) => void;
}) {
  // A worker without a Pod yet can list several nodes, which no single page shows.
  const onOpen = worker.node.includes(",") ? undefined : onSelectNode;
  return <WorkerChip name={worker.node} label={workerNodeLabel(nodes, worker)} onOpen={onOpen} />;
}
