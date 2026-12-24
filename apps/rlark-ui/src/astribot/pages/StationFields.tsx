import type { ReactNode } from "react";
import { CircleCheck, CircleHelp, CircleX } from "lucide-react";
import { CopyButton } from "../components/CopyButton";
import { Fact } from "../components/Fact";
import { StatusPill } from "../components/StatusPill";
import { bilingual, type ZhEn } from "../i18n";
import {
  stationPhaseLabel, stationStatusClass, type StationNetworkState, type StationPhase,
} from "../lib/stationDisplay";

const networkBadges: Record<
  StationNetworkState,
  { icon: typeof CircleCheck; label: ZhEn }
> = {
  verified: { icon: CircleCheck, label: ["已验证", "Verified"] },
  failed: { icon: CircleX, label: ["探测失败", "Probe failed"] },
  unknown: { icon: CircleHelp, label: ["未知", "Unknown"] },
};

export function PhaseStatus({ phase, className = "", zh }: { phase: StationPhase; className?: string; zh: boolean }) {
  return (
    <StatusPill tone={`${stationStatusClass(phase)} ${className}`.trim()}>{stationPhaseLabel(phase, zh)}</StatusPill>
  );
}

export function NetworkBadge({
  state,
  zh,
}: {
  state: StationNetworkState;
  zh: boolean;
}) {
  const { icon: Icon, label } = networkBadges[state];
  return (
    <span className={`station-network station-network-${state}`}>
      <Icon size={14} aria-hidden="true" />
      {bilingual(zh)(...label)}
    </span>
  );
}

export function CopyValue({ value, zh }: { value?: string; zh: boolean }) {
  if (!value) return <strong>—</strong>;
  return (
    <span className="station-copy-value">
      <code className="inline-code" title={value}>
        {value}
      </code>
      <CopyButton value={value} zh={zh} iconOnly />
    </span>
  );
}

export function DetailField({
  label,
  children,
  wide,
}: {
  label: string;
  children: ReactNode;
  wide?: boolean;
}) {
  return (
    <Fact className={`station-detail-field${wide ? " is-wide" : ""}`} label={label}>
      {children}
    </Fact>
  );
}
