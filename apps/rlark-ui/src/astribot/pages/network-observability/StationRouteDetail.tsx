import type { ReactNode } from "react";
import { ArrowLeftRight, ArrowRight } from "lucide-react";
import { bilingual, type ZhEn } from "../../i18n";
import { stationFormatters } from "../../lib/stationFormat";
import type { stationClusterLabels, StationMember, StationNodeRoute } from "../../lib/stationOverview";
import { stationLinkRates, type StationTelemetryPath } from "../../lib/stationTelemetry";
import { stationSegmentTrend, type StationTrends } from "../../lib/stationTrends";
import { ProbeReading } from "./ProbeReading";
import { StationRouteGraph } from "./StationRouteGraph";
import { StationTrend } from "./StationTrend";

function peerReportLabel(path: StationTelemetryPath | undefined, zh: boolean): string {
  const t = bilingual(zh);
  if (!path?.wireguardPeer) return t("未见对端上报", "No peer report");
  return path.stale
    ? t("对端上报已过期", "Peer report stale")
    : t("对端已上报", "Peer reported");
}

function Reading({ label, note, children }: { label: string; note?: string; children: ReactNode }) {
  return (
    <div>
      <dt>{label}</dt>
      <dd>
        {children}
        {note && <small>{note}</small>}
      </dd>
    </div>
  );
}

function SegmentMetrics({ path, zh }: { path?: StationTelemetryPath; zh: boolean }) {
  const t = bilingual(zh);
  const { stamp, bytes, rate } = stationFormatters(zh);
  const { upload, download } = path ? stationLinkRates(path) : {};
  const total = (count: number | undefined) => `${bytes(count)} ${t("累计", "total")}`;
  return (
    <dl className="station-segment-metrics">
      <Reading label="HTTP RTT">
        <ProbeReading path={path} zh={zh} />
      </Reading>
      <Reading label={t("上传", "Upload")} note={total(path?.sentBytes)}>
        {rate(upload)}
      </Reading>
      <Reading label={t("下载", "Download")} note={total(path?.receivedBytes)}>
        {rate(download)}
      </Reading>
      <Reading
        label={t("最近握手", "Last handshake")}
        note={`${t("上报", "Reported")} ${stamp(path?.observedAt)}`}
      >
        {stamp(path?.latestHandshake)}
      </Reading>
    </dl>
  );
}

function SegmentList({
  segments,
  trends,
  trendNow,
  zh,
}: {
  segments: StationNodeRoute["segments"];
  trends: StationTrends | undefined;
  trendNow: number;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <section
      className="station-segments"
      aria-label={t("WireGuard 分段", "WireGuard segments")}
    >
      <h4>{t("WireGuard 分段", "WireGuard segments")}</h4>
      {!segments.length && (
        <p className="station-muted">{t("暂无分段观测", "No segment observations")}</p>
      )}
      {segments.map(({ source: from, target: to, path }) => (
        <div className="station-segment" key={to.id}>
          <div className="station-segment-name">
            <strong>
              {from.node} → {to.node}
            </strong>
            <small>{peerReportLabel(path, zh)}</small>
          </div>
          <SegmentMetrics path={path} zh={zh} />
          <div className="station-segment-trend">
            <StationTrend
              key={from.id}
              samples={stationSegmentTrend(trends, from.id, to.id)}
              now={trendNow}
              zh={zh}
            />
          </div>
        </div>
      ))}
    </section>
  );
}

function PairMetrics({ probe, zh }: { probe?: StationTelemetryPath; zh: boolean }) {
  const t = bilingual(zh);
  const { stamp, rtt } = stationFormatters(zh);
  const connectMs = probe?.stale ? undefined : probe?.connectMs;
  return (
    <dl className="station-pair-metrics">
      <Reading label={t("端到端 HTTP RTT", "End-to-end HTTP RTT")}>
        <ProbeReading path={probe} zh={zh} />
      </Reading>
      <Reading label={t("TCP 建连", "TCP connect")}>
        {connectMs === undefined ? "—" : rtt(connectMs)}
      </Reading>
      <Reading label={t("丢包率", "Packet loss")}>{t("未采集", "Not measured")}</Reading>
      <Reading label={t("探测时间", "Probe time")}>{stamp(probe?.observedAt)}</Reading>
    </dl>
  );
}

const routeNames: Record<StationNodeRoute["kind"], ZhEn> = {
  direct: ["WireGuard 直连对端", "Direct WireGuard peer"],
  relay: ["中继两段均有上报", "Both relay segments reported"],
  partial: ["部分中继分段待确认", "Incomplete relay evidence"],
  unknown: ["路径待确认", "Path unconfirmed"],
};

type RouteHeadProps = {
  directionSource: StationMember;
  direction: StationNodeRoute;
  labels: ReturnType<typeof stationClusterLabels>;
  reversed: boolean;
  zh: boolean;
  onToggleReverse: () => void;
};

function RouteHead({ directionSource, direction, labels, reversed, zh, onToggleReverse }: RouteHeadProps) {
  const t = bilingual(zh);
  return (
    <header className="station-node-detail-head">
      <div>
        <h3>
          {directionSource.node}
          <ArrowRight size={17} aria-hidden="true" />
          {direction.target.node}
        </h3>
        <p>
          {labels.cluster(directionSource.cluster)} → {labels.cluster(direction.target.cluster)} ·{" "}
          {t(...routeNames[direction.kind])}
        </p>
      </div>
      <button
        type="button"
        className="netobs-btn"
        aria-pressed={reversed}
        onClick={onToggleReverse}
      >
        <ArrowLeftRight size={15} aria-hidden="true" />
        {t("查看反向", "Reverse direction")}
      </button>
    </header>
  );
}

export function RouteDirectionDetail({
  directionSource,
  direction,
  labels,
  reversed,
  trends,
  trendNow,
  paused,
  zh,
  onToggleReverse,
}: RouteHeadProps & { trends: StationTrends | undefined; trendNow: number; paused: boolean }) {
  const t = bilingual(zh);
  const { rtt, rate } = stationFormatters(zh);
  return (
    <section className="station-node-detail" aria-label={t("节点路径详情", "Node path details")}>
      <RouteHead
        directionSource={directionSource}
        direction={direction}
        labels={labels}
        reversed={reversed}
        zh={zh}
        onToggleReverse={onToggleReverse}
      />
      <PairMetrics probe={direction.probe} zh={zh} />
      <StationRouteGraph
        source={directionSource}
        route={direction}
        labelCluster={labels.cluster}
        formatRate={rate}
        formatRtt={rtt}
        zh={zh}
        paused={paused}
      />
      <SegmentList segments={direction.segments} trends={trends} trendNow={trendNow} zh={zh} />
      <p className="station-route-note">
        {t(
          "端到端探测由来源独立发起。分段速率按起点的 WireGuard 对端计数计算，共享中继可能包含其他节点的流量。",
          "The source probes the destination independently. Segment rates use the starting peer’s WireGuard counters. Shared relays can carry other nodes’ traffic.",
        )}
      </p>
    </section>
  );
}
