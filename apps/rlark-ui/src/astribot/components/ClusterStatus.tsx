import { bilingual } from "../i18n";
import { clusterPhaseLabels } from "../lib/clusterDisplay";

export function ClusterStatus({ phase, zh }: { phase: string; zh: boolean }) {
  const label = clusterPhaseLabels[phase];
  return (
    <span className={`cluster-health-badge ${phase.toLowerCase()}`}>
      <i /> {label ? bilingual(zh)(...label) : phase}
    </span>
  );
}
