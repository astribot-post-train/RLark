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
  type NetworkTone,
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

type SourceCardProps = Pick<PathDetailProps, "lang" | "selectedPath" | "overlays" | "serverTime">;

function Fact({ label, children, mono = true }: { label: string; children: ReactNode; mono?: boolean }) {
  return (
    <div className="netobs-kv">
      <span>{label}</span>
      <b className={mono ? "netobs-mono" : undefined}>{children}</b>
    </div>
  );
}

function SourceCard({ title, shown, tone, state, children }: {
  title: string;
  shown: boolean;
  tone: NetworkTone;
  state: string;
  children: ReactNode;
}) {
  return (
    <div className={`netobs-source-card ${shown ? "" : "netobs-tile-muted"}`}>
      <div className="netobs-source-head">
        <h3>{title}</h3>
        <span className={`netobs-chip netobs-chip-${tone}`}>{state}</span>
      </div>
      <div className="netobs-kv-list">{children}</div>
    </div>
  );
}

function ProbeCard({ lang, selectedPath, overlays, serverTime }: SourceCardProps) {
  const t = bilingual(lang === "zh");
  const { probe, probeConfigured } = selectedPath;
  const badge = describeSourceState(probe?.state, lang);
  return (
    <SourceCard
      title={t("诊断探测（独立数据源）", "Diagnostic Probe")} shown={overlays.diagnostic}
      tone={badge.tone} state={probeConfigured ? badge.label : t("未配置", "Unconfigured")}
    >
      <Fact label={t("探测状态", "Probe State")}>{classifyPathStatus(selectedPath, lang).label}</Fact>
      <Fact label="RTT P50 / P95">{`${formatRttMs(probe?.rttP50Ms)} / ${formatRttMs(probe?.rttP95Ms)}`}</Fact>
      <Fact label={t("建连 P50 / P95", "Connect P50 / P95")}>
        {`${formatRttMs(probe?.connectP50Ms)} / ${formatRttMs(probe?.connectP95Ms)}`}
      </Fact>
      <Fact label={t("无应答率", "No Reply Rate")}>{formatNoReplyRate(probe, true)}</Fact>
      <Fact label={t("采集窗口", "Window")}>{formatWindowRange(probe)}</Fact>
      <Fact label={t("最近更新", "Last Updated")}>
        {`${formatUtcClock(probe?.lastUpdatedAt)} (${formatAge(probe?.lastUpdatedAt, serverTime, lang)})`}
      </Fact>
    </SourceCard>
  );
}

function BusinessCard({ lang, selectedPath, overlays, serverTime }: SourceCardProps) {
  const t = bilingual(lang === "zh");
  const { business, businessExpected } = selectedPath;
  const badge = describeSourceState(business?.state, lang);
  return (
    <SourceCard
      title={t("业务采集（独立数据源）", "Business Forwarding")} shown={overlays.business}
      tone={badge.tone} state={businessExpected ? badge.label : t("仅诊断", "Probe only")}
    >
      <Fact label={t("上行 / 下行", "Up / Down")}>{formatDirectionalRate(business)}</Fact>
      <Fact label={t("采集窗口", "Window")}>{formatWindowRange(business)}</Fact>
      <Fact label={t("最近更新", "Last Updated")}>
        {`${formatUtcClock(business?.lastUpdatedAt)} (${formatAge(business?.lastUpdatedAt, serverTime, lang)})`}
      </Fact>
      <Fact label={t("统计口径", "Scope")} mono={false}>
        {t("仅统计完整窗口内源侧转发应用字节，不含探针与控制流量", "Source-forwarded application bytes over complete windows only")}
      </Fact>
    </SourceCard>
  );
}

// One path: its trend over the chosen range, and what each of the two sources last said.
export function PathDetail({ samples, rangeSeconds, onRange, ...source }: PathDetailProps) {
  const { lang, selectedPath } = source;
  const zh = lang === "zh";
  const t = bilingual(zh);
  const [trendMetric, setTrendMetric] = useState<NetworkTrendMetric>("rtt");
  const { health } = selectedPath;
  const online = (value: boolean | null) => {
    if (value === null) return t("未知", "Unknown");
    return value ? t("在线", "Online") : t("离线", "Offline");
  };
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
        <ProbeCard {...source} />
        <BusinessCard {...source} />
      </div>
    </section>
  );
}
