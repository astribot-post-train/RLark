import { clusterPhaseLabels } from "../lib/clusterDisplay";

export function ClusterStatus({ phase, zh }: { phase: string; zh: boolean }) {
  return (
    <span className={`cluster-health-badge ${phase.toLowerCase()}`}>
      <i /> {clusterPhaseLabels[phase]?.[zh ? 0 : 1] ?? phase}
    </span>
  );
}
