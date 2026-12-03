import type { ClusterSummary } from "../../types";
import { clusterLabel } from "../lib/displayName.js";
import { clusterForStation } from "../lib/stationDisplay.js";
import { RealName } from "./NodeName.js";

// A namespace's cluster as the console shows it: its display name, followed
// by its ID in muted monospace when the two differ; stacked puts the ID on a
// line of its own, so a narrow column shows both in full.
export function ClusterName({
  clusters,
  namespace,
  stacked,
}: {
  clusters: ClusterSummary[];
  namespace: string;
  stacked?: boolean;
}) {
  const label = clusterLabel(clusters, namespace);
  const id = clusterForStation(clusters, namespace)?.id ?? namespace;
  if (stacked) {
    return (
      <span className="cluster-name stacked">
        <span>{label}</span>
        {label !== id && <span className="real-name">{id}</span>}
      </span>
    );
  }
  return (
    <span className="cluster-name">
      <RealName label={label} name={id} />
    </span>
  );
}
