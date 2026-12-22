import { ArrowUpDown } from "lucide-react";
import type { NetworkPathSummary, NetworkPathsSort } from "./api";
import type { Lang } from "../../i18n";
import { bilingual } from "../i18n";
import type { NetworkObservabilityState } from "../lib/networkController.js";
import {
  classifyPathStatus,
  describeSourceState,
  formatAge,
  formatDirectionalRate,
  formatNoReplyRate,
  formatRttMs,
  formatUtcClock,
} from "../lib/networkObservability";
import { recordedTransportLabel } from "../pages/network-observability/model";

interface PathTableProps {
  items: NetworkPathSummary[];
  state: NetworkObservabilityState;
  lang: Lang;
  clusterNameById: Map<string, string>;
  onSort: (column: NetworkPathsSort) => void;
  onSelect: (pathId: string) => void;
}

type PathRowProps = Omit<PathTableProps, "items" | "onSort"> & { item: NetworkPathSummary };

// One source's freshness on a path: how old its last sample is, or why there is none to show.
function FreshnessDot({ item, source, state, lang }: Pick<PathRowProps, "item" | "state" | "lang"> & {
  source: "diagnostic" | "business";
}) {
  const t = bilingual(lang === "zh");
  const { enabled, sample, name } = {
    diagnostic: { enabled: item.probeConfigured, sample: item.probe, name: t("诊断", "Diagnostic") },
    business: { enabled: item.businessExpected, sample: item.business, name: t("业务", "Business") },
  }[source];
  const badge = describeSourceState(sample?.state, lang);
  let tone = badge.tone;
  let freshness = `${badge.label} · ${formatAge(sample?.lastUpdatedAt, state.overview?.serverTime, lang)}`;
  if (!state.overlays[source] || !enabled) {
    tone = "muted";
    freshness = state.overlays[source] ? t("未配置", "Unconfigured") : t("已隐藏", "Overlay hidden");
  }
  const label = `${name} · ${freshness}`;
  return <span className={`netobs-dot netobs-dot-${tone}`} role="img" title={label} aria-label={label} />;
}

function PathRow({ item, state, lang, clusterNameById, onSelect }: PathRowProps) {
  const status = classifyPathStatus(item, lang);
  const selected = item.pathId === state.selectedPathId;
  const clusterName = (id: string) => clusterNameById.get(id) ?? id;
  const { diagnostic, business } = state.overlays;
  return (
    <tr className={selected ? "selected" : ""} onClick={() => onSelect(item.pathId)}>
      <td>
        <div className="netobs-path-cell">
          <button type="button" className="netobs-path-button netobs-mono" aria-pressed={selected}>
            {item.source.name} → {item.destination.name}
          </button>
          <small>{clusterName(item.source.clusterId)} → {clusterName(item.destination.clusterId)}</small>
        </div>
      </td>
      <td><span className="netobs-pill">{recordedTransportLabel(item.transport, lang === "zh")}</span></td>
      <td><span className={`netobs-chip netobs-chip-${status.tone}`} title={status.hint}>{status.label}</span></td>
      <td><FreshnessDot item={item} source="diagnostic" state={state} lang={lang} /></td>
      <td><FreshnessDot item={item} source="business" state={state} lang={lang} /></td>
      <td className="netobs-mono">{business ? formatDirectionalRate(item.business) : "—"}</td>
      <td className="netobs-mono">{diagnostic ? formatNoReplyRate(item.probe) : "—"}</td>
      <td className="netobs-mono">{diagnostic ? formatRttMs(item.probe?.rttP95Ms) : "—"}</td>
      <td className="netobs-mono">{diagnostic ? formatRttMs(item.probe?.connectP95Ms) : "—"}</td>
      <td className="netobs-mono">{formatUtcClock(item.probe?.lastUpdatedAt ?? item.business?.lastUpdatedAt)}</td>
    </tr>
  );
}

export function PathTable({ items, onSort, ...row }: PathTableProps) {
  const t = bilingual(row.lang === "zh");
  const sortHeader = (column: NetworkPathsSort, label: string) => (
    <th scope="col">
      <button type="button" className="netobs-sort-btn" onClick={() => onSort(column)}>
        <span>{label}</span>
        <ArrowUpDown size={12} />
      </button>
    </th>
  );
  return (
    <div className="netobs-table-scroll">
      <table className="netobs-table">
        <thead>
          <tr>
            <th scope="col">{t("源 → 目的", "Source → Destination")}</th>
            <th scope="col">{t("链路", "Transport")}</th>
            {sortHeader("state", t("状态", "State"))}
            <th scope="col" title={t("诊断新鲜度", "Diagnostic freshness")}>{t("探测", "Probe")}</th>
            <th scope="col" title={t("业务新鲜度", "Business freshness")}>{t("业务", "Business")}</th>
            {sortHeader("upBps", t("上行 / 下行", "Up / Down"))}
            {sortHeader("noReplyRate", t("无应答率", "No Reply Rate"))}
            {sortHeader("rttP95Ms", "RTT P95")}
            <th scope="col" className="netobs-mono">{t("建连 P95", "Connect P95")}</th>
            {sortHeader("updatedAt", t("更新时间", "Updated"))}
          </tr>
        </thead>
        <tbody>
          {items.map((item) => <PathRow key={item.pathId} item={item} {...row} />)}
        </tbody>
      </table>
    </div>
  );
}
