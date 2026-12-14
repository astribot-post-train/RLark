import { useState, type ReactNode } from "react";
import type { NetworkPathSummary, NetworkPathSamplesResponse, NetworkSampleRangeSeconds } from "../../api";
import type { Lang } from "../../i18n";
import { bilingual } from "../i18n";
import {
  classifyPathStatus,
  describeSourceState,
  formatAge,
  formatDirectionalRate,
  formatNoReplyRate,
  formatRttMs,
  formatUtcClock,
  formatWindowRange,
  type NetworkTrendMetric,
  type OverlayLayers,
} from "../lib/networkObservability";
import { recordedTransportLabel } from "../pages/network-observability/model";
import { TrendChart } from "./TrendChart";

interface PathDetailProps {
  lang: Lang;
  selectedPath: NetworkPathSummary;
  samples: NetworkPathSamplesResponse | null;
  overlays: OverlayLayers;
  serverTime?: string;
  rangeSeconds: NetworkSampleRangeSeconds;
  onRange: (range: NetworkSampleRangeSeconds) => void;
}

export function PathDetail({ lang, selectedPath, samples, overlays, serverTime, rangeSeconds, onRange }: PathDetailProps) {
  const zh = lang === "zh";
  const t = bilingual(zh);
  const [trendMetric, setTrendMetric] = useState<NetworkTrendMetric>("rtt");
  const { probe, business, health } = selectedPath;
  const probeBadge = describeSourceState(probe?.state, lang);
  const businessBadge = describeSourceState(business?.state, lang);
  const online = (value: boolean | null) => (value === null ? t("未知", "Unknown") : value ? t("在线", "Online") : t("离线", "Offline"));
  const kv = (label: string, value: ReactNode, mono = true) => (
    <div className="netobs-kv">
      <span>{label}</span>
      <b className={mono ? "netobs-mono" : undefined}>{value}</b>
    </div>
  );
  const lastUpdated = (at: string | null | undefined) =>
    kv(
      t("最近更新", "Last Updated"),
      `${formatUtcClock(at)} (${formatAge(at, serverTime, lang)})`,
    );
  return (
    <section className="netobs-panel netobs-detail" aria-labelledby="netobs-detail-heading">
      <div className="netobs-panel-head">
        <div>
          <h2 id="netobs-detail-heading">{`${selectedPath.source.name} → ${selectedPath.destination.name}`}</h2>
          <p className="netobs-detail-meta">
            {recordedTransportLabel(selectedPath.transport, zh)} ·{" "}
            {t("源节点", "Source")}: {online(health.sourceOnline)} ·{" "}
            {t("目的节点", "Destination")}: {online(health.destinationOnline)}
            {health.reason ? ` · ${health.reason}` : ""}
          </p>
        </div>
        <div className="netobs-table-filters">
          <select
            aria-label={t("趋势指标", "Trend metric")}
            value={trendMetric}
            onChange={(event) => setTrendMetric(event.target.value as NetworkTrendMetric)}
          >
            <option value="rtt">RTT P95</option>
            <option value="loss">{t("无应答率", "No Reply Rate")}</option>
            <option value="up">{t("业务上行", "Business Up")}</option>
            <option value="down">{t("业务下行", "Business Down")}</option>
          </select>
          <select
            aria-label={t("趋势时间范围", "Trend range")}
            value={String(rangeSeconds)}
            onChange={(event) => onRange(Number(event.target.value) as NetworkSampleRangeSeconds)}
          >
            <option value="300">{t("近 5 分钟", "Last 5 min")}</option>
            <option value="900">{t("近 15 分钟", "Last 15 min")}</option>
          </select>
        </div>
      </div>

      <TrendChart selectedPath={selectedPath} samples={samples} metric={trendMetric} zh={zh} />
      <div className="netobs-detail-grid">
        <div className={`netobs-source-card ${!overlays.diagnostic ? "netobs-tile-muted" : ""}`}>
          <div className="netobs-source-head">
            <h3>{t("诊断探测（独立数据源）", "Diagnostic Probe")}</h3>
            <span className={`netobs-chip netobs-chip-${probeBadge.tone}`}>
              {selectedPath.probeConfigured ? probeBadge.label : t("未配置", "Unconfigured")}
            </span>
          </div>
          <div className="netobs-kv-list">
            {kv(t("探测状态", "Probe State"), classifyPathStatus(selectedPath, lang).label)}
            {kv("RTT P50 / P95", `${formatRttMs(probe?.rttP50Ms)} / ${formatRttMs(probe?.rttP95Ms)}`)}
            {kv(t("建连 P50 / P95", "Connect P50 / P95"), `${formatRttMs(probe?.connectP50Ms)} / ${formatRttMs(probe?.connectP95Ms)}`)}
            {kv(t("无应答率", "No Reply Rate"), formatNoReplyRate(probe, true))}
            {kv(t("采集窗口", "Window"), formatWindowRange(probe))}
            {lastUpdated(probe?.lastUpdatedAt)}
          </div>
        </div>

        <div className={`netobs-source-card ${!overlays.business ? "netobs-tile-muted" : ""}`}>
          <div className="netobs-source-head">
            <h3>{t("业务采集（独立数据源）", "Business Forwarding")}</h3>
            <span className={`netobs-chip netobs-chip-${businessBadge.tone}`}>
              {selectedPath.businessExpected ? businessBadge.label : t("仅诊断", "Probe only")}
            </span>
          </div>
          <div className="netobs-kv-list">
            {kv(t("上行 / 下行", "Up / Down"), formatDirectionalRate(business))}
            {kv(t("采集窗口", "Window"), formatWindowRange(business))}
            {lastUpdated(business?.lastUpdatedAt)}
            {kv(
              t("统计口径", "Scope"),
              t("仅统计完整窗口内源侧转发应用字节，不含探针与控制流量", "Source-forwarded application bytes over complete windows only"),
              false,
            )}
          </div>
        </div>
      </div>
    </section>
  );
}
