import type { ReactNode } from "react";
import type { Lang } from "../../i18n";
import { bilingual } from "../i18n";
import type { NetworkObservabilityState } from "../lib/networkController.js";
import { formatRateMbps, formatUtcClock } from "../lib/networkObservability";

function Tile({ label, value, shown = true, children }: {
  label: string;
  value: ReactNode;
  shown?: boolean;
  children: ReactNode;
}) {
  return (
    <div className={`netobs-tile ${shown ? "" : "netobs-tile-muted"}`}>
      <span className="netobs-tile-label">{label}</span>
      <strong className="netobs-mono">{value}</strong>
      {children}
    </div>
  );
}

// The small print of the probe, business and rate tiles.
function kpiNotes({ overview, overlays: { diagnostic, business } }: NetworkObservabilityState, t: ReturnType<typeof bilingual>) {
  const coverage = overview?.coverage;
  const probeNote = () => {
    if (!diagnostic) return t("诊断覆盖层已隐藏", "Diagnostic overlay hidden");
    if (!coverage?.probeUpdatedAt) return t("暂无新鲜探测", "No fresh probe yet");
    return `${t("新鲜 / 已配置 · 更新", "Fresh / configured ·")} ${formatUtcClock(coverage.probeUpdatedAt)}`;
  };
  const businessNote = () => {
    if (!business) return t("业务覆盖层已隐藏", "Business overlay hidden");
    if (!coverage?.businessUpdatedAt) return t("暂无有效业务读数", "No fresh business reading");
    return `${t("有效新鲜 / 预期 · 更新", "Fresh valid / expected ·")} ${formatUtcClock(coverage.businessUpdatedAt)}`;
  };
  const rateNote = () => {
    if (!business) return t("业务覆盖层已隐藏", "Business overlay hidden");
    if (!coverage?.freshBusinessPaths) return t("暂无有效业务窗口", "No valid business window");
    return t(
      `${coverage.freshBusinessPaths} 条有效路径 · 完整窗口之和`,
      `${coverage.freshBusinessPaths} valid paths · complete window sum`,
    );
  };
  return { probe: probeNote(), business: businessNote(), rate: rateNote() };
}

// What the snapshot covers: nodes, fresh probes and business readings, anomalies and the forwarded rate.
export function KpiTiles({ state, lang, clusterCount, onLocateAnomaly }: {
  state: NetworkObservabilityState;
  lang: Lang;
  clusterCount: number;
  onLocateAnomaly: () => void;
}) {
  const t = bilingual(lang === "zh");
  const coverage = state.overview?.coverage;
  const anomalies = coverage?.anomalies ?? 0;
  const { diagnostic, business } = state.overlays;
  const notes = kpiNotes(state, t);

  return (
    <section className="netobs-kpis" aria-label={t("观测摘要", "Observability Summary")}>
      <Tile label={t("登记节点", "Registered Nodes")} value={coverage?.registeredNodes ?? "—"}>
        <small>
          {state.scope.cluster ? t("当前所选集群", "Selected cluster") : t(`${clusterCount} 个集群`, `${clusterCount} clusters`)}
        </small>
      </Tile>
      <Tile
        label={t("探测覆盖", "Probe Coverage")}
        value={coverage ? `${coverage.freshProbes} / ${coverage.configuredProbes}` : "—"}
        shown={diagnostic}
      >
        <small>{notes.probe}</small>
      </Tile>
      <Tile
        label={t("业务采集覆盖", "Business Coverage")}
        value={coverage ? `${coverage.freshBusinessPaths} / ${coverage.expectedBusinessPaths}` : "—"}
        shown={business}
      >
        <small>{t("业务覆盖仅包含已配置路径", "Business coverage includes only configured paths")}</small>
        <small>{notes.business}</small>
      </Tile>
      <button type="button" className="netobs-tile netobs-tile-button" disabled={anomalies === 0} onClick={onLocateAnomaly}>
        <span className="netobs-tile-label">{t("异常路径", "Anomalous Paths")}</span>
        <strong className={`netobs-mono ${anomalies > 0 ? "netobs-text-warn" : ""}`}>{coverage?.anomalies ?? "—"}</strong>
        <small>{t("新鲜探测降级、超时或不可达 · 点击定位", "Fresh degraded, timeout or unreachable · Click to locate")}</small>
      </button>
      <Tile
        label={t("业务转发速率", "Business Forwarding Rate")}
        value={business && coverage ? `${formatRateMbps(coverage.businessRateBps)} Mbps` : "—"}
        shown={business}
      >
        <small>{notes.rate}</small>
      </Tile>
    </section>
  );
}
