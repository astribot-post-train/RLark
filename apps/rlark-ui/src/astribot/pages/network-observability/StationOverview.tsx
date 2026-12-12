import { ArrowLeftRight, ArrowRight, Search } from "lucide-react";
import { useMemo, useState } from "react";
import {
  buildStationOverview,
  stationNodeRoutes,
  type stationClusterLabels,
  type StationNodeRoute,
} from "../../lib/stationOverview";
import {
  stationLinkRates,
  type StationTelemetryPath,
} from "../../lib/stationTelemetry";
import {
  stationSegmentTrend,
  type StationTrends,
} from "../../lib/stationTrends";
import { StationRouteGraph } from "./StationRouteGraph";
import { StationTrend } from "./StationTrend";
import type { StationNodeSelection } from "./StationMap";
import "./station-overview.css";

const pageSize = 12;

type Props = {
  data: ReturnType<typeof buildStationOverview>;
  labels: ReturnType<typeof stationClusterLabels>;
  trends: StationTrends | undefined;
  trendNow: number;
  entry: StationNodeSelection;
  zh: boolean;
  loading: boolean;
  paused: boolean;
};

export function StationOverview({
  data,
  labels,
  trends,
  trendNow,
  entry,
  zh,
  loading,
  paused,
}: Props) {
  const [sourceID, setSourceID] = useState(entry.source ?? "");
  const [sourceSite, setSourceSite] = useState(entry.site ?? "");
  const [clusterID, setClusterID] = useState("");
  const [query, setQuery] = useState("");
  const [page, setPage] = useState<number>();
  const [targetID, setTargetID] = useState(entry.target ?? "");
  const [reversed, setReversed] = useState(entry.reverse ?? false);
  const sourceSites = [...new Set(data.scoped.map(({ site }) => site))];
  const activeSite = sourceSites.includes(sourceSite) ? sourceSite : "";
  const sourceOptions = data.scoped.filter(
    (member) => !activeSite || member.site === activeSite,
  );
  const source =
    sourceOptions.find((member) => member.id === sourceID) ??
    data.sources.find((member) => !activeSite || member.site === activeSite) ??
    sourceOptions[0];
  const routes = useMemo(
    () => (source ? stationNodeRoutes(data, source) : []),
    [data, source],
  );
  const clusters = [...new Set(routes.map(({ target }) => target.cluster))];
  const activeCluster = clusters.includes(clusterID) ? clusterID : "";
  const search = query.trim().toLowerCase();
  const matching = routes.filter(
    ({ target }) =>
      (!activeCluster || target.cluster === activeCluster) &&
      `${target.id} ${labels.cluster(target.cluster)}`
        .toLowerCase()
        .includes(search),
  );
  const lastPage = Math.max(0, Math.ceil(matching.length / pageSize) - 1);
  const selected =
    matching.find(({ target }) => target.id === targetID) ??
    matching.find(
      ({ probe, kind }) => probe || kind === "relay" || kind === "direct",
    ) ??
    matching[0];
  const selectedIndex = selected ? matching.indexOf(selected) : -1;
  // A map drill-down may select a pair beyond the first page of the peer list.
  const currentPage = Math.min(
    page ?? (selectedIndex >= 0 ? Math.floor(selectedIndex / pageSize) : 0),
    lastPage,
  );
  const visible = matching.slice(
    currentPage * pageSize,
    (currentPage + 1) * pageSize,
  );
  const directionSource = reversed ? selected?.target : source;
  const direction = useMemo(() => {
    if (!reversed || !selected || !source) return selected;
    return stationNodeRoutes(data, selected.target).find(
      ({ target }) => target.id === source.id,
    );
  }, [data, reversed, selected, source]);

  const fmt = new Intl.NumberFormat(zh ? "zh-CN" : "en", {
    maximumFractionDigits: 2,
  });
  const dateTime = new Intl.DateTimeFormat(zh ? "zh-CN" : "en", {
    dateStyle: "short",
    timeStyle: "medium",
  });
  const stamp = (value?: string) =>
    value && Number.isFinite(Date.parse(value))
      ? dateTime.format(new Date(value))
      : "—";
  const rtt = (ms: number) => `${fmt.format(ms)} ms`;
  const bytes = (value?: number, unit = "") => {
    if (value === undefined) return "—";
    const scale =
      value >= 2 ** 30
        ? 2 ** 30
        : value >= 2 ** 20
          ? 2 ** 20
          : value >= 1024
            ? 1024
            : 1;
    return `${fmt.format(value / scale)} ${scale === 2 ** 30 ? "GiB" : scale === 2 ** 20 ? "MiB" : scale === 1024 ? "KiB" : "B"}${unit}`;
  };
  const probe = (path?: StationTelemetryPath) => {
    if (path?.connected === undefined)
      return (
        <span className="station-muted">{zh ? "未探测" : "Unmeasured"}</span>
      );
    if (path.stale)
      return <span data-tone="stale">{zh ? "探测已过期" : "Probe stale"}</span>;
    if (!path.connected)
      return <span data-tone="failed">{zh ? "探测失败" : "Probe failed"}</span>;
    return (
      <span data-tone="good">
        {path.responseUs === undefined
          ? zh
            ? "可达"
            : "Reachable"
          : rtt(path.responseUs / 1000)}
      </span>
    );
  };
  const routeNames: Record<StationNodeRoute["kind"], string> = {
    direct: zh ? "WireGuard 直连对端" : "Direct WireGuard peer",
    relay: zh ? "中继两段均有上报" : "Both relay segments reported",
    partial: zh ? "部分中继分段待确认" : "Incomplete relay evidence",
    unknown: zh ? "路径待确认" : "Path unconfirmed",
  };
  const resetTarget = () => {
    setTargetID("");
    setPage(0);
    setReversed(false);
  };
  const pickTarget = (id: string) => {
    setTargetID(id);
    setReversed(false);
  };

  return (
    <div className="station-overview">
      <div className="station-route-filters">
        <label>
          {zh ? "来源站点" : "Source site"}
          <select
            value={activeSite}
            onChange={(event) => {
              setSourceSite(event.target.value);
              setSourceID("");
              resetTarget();
            }}
          >
            <option value="">{zh ? "全部站点" : "All sites"}</option>
            {sourceSites.map((site) => (
              <option key={site} value={site}>
                {labels.site(site)}
              </option>
            ))}
          </select>
        </label>
        <label>
          {zh ? "来源节点" : "Source node"}
          <select
            value={source?.id ?? ""}
            disabled={!source}
            onChange={(event) => {
              setSourceID(event.target.value);
              resetTarget();
            }}
          >
            {!source && <option value="">—</option>}
            {sourceOptions.map((member) => (
              <option key={member.id} value={member.id}>
                {member.node} ({labels.cluster(member.cluster)})
              </option>
            ))}
          </select>
        </label>
        <label>
          {zh ? "目标集群" : "Destination cluster"}
          <select
            value={activeCluster}
            onChange={(event) => {
              setClusterID(event.target.value);
              resetTarget();
            }}
          >
            <option value="">{zh ? "全部集群" : "All clusters"}</option>
            {clusters.map((id) => (
              <option key={id} value={id}>
                {labels.cluster(id)}
              </option>
            ))}
          </select>
        </label>
        <label>
          {zh ? "目标节点" : "Destination node"}
          <span className="station-search">
            <Search size={15} aria-hidden="true" />
            <input
              type="search"
              value={query}
              placeholder={zh ? "搜索节点或集群" : "Search nodes or clusters"}
              onChange={(event) => {
                setQuery(event.target.value);
                resetTarget();
              }}
            />
          </span>
        </label>
      </div>
      <div className="station-node-workspace">
        <section
          className="station-peer-list"
          aria-label={zh ? "目标节点列表" : "Destination nodes"}
        >
          <header>
            <strong>{zh ? "目标节点" : "Destinations"}</strong>
            <small>HTTP RTT</small>
          </header>
          {visible.map(({ target, probe: path }) => (
            <button
              type="button"
              key={target.id}
              aria-pressed={selected?.target.id === target.id}
              onClick={() => pickTarget(target.id)}
            >
              <span>
                <strong>{target.node}</strong>
                <small>{labels.cluster(target.cluster)}</small>
              </span>
              {probe(path)}
            </button>
          ))}
          {!visible.length && (
            <p className="station-empty-row" role="status">
              {loading
                ? zh
                  ? "加载 Station 上报…"
                  : "Loading Station reports…"
                : zh
                  ? "没有匹配的目标节点"
                  : "No matching destinations"}
            </p>
          )}
          {lastPage > 0 && (
            <div className="netobs-pagination">
              <button
                type="button"
                className="netobs-btn"
                disabled={!currentPage}
                onClick={() => setPage(currentPage - 1)}
              >
                {zh ? "上一页" : "Previous"}
              </button>
              <span>
                {currentPage + 1} / {lastPage + 1}
              </span>
              <button
                type="button"
                className="netobs-btn"
                disabled={currentPage >= lastPage}
                onClick={() => setPage(currentPage + 1)}
              >
                {zh ? "下一页" : "Next"}
              </button>
            </div>
          )}
        </section>
        {directionSource && direction && (
          <section
            className="station-node-detail"
            aria-label={zh ? "节点路径详情" : "Node path details"}
          >
            <header className="station-node-detail-head">
              <div>
                <h3>
                  {directionSource.node}
                  <ArrowRight size={17} aria-hidden="true" />
                  {direction.target.node}
                </h3>
                <p>
                  {labels.cluster(directionSource.cluster)} →{" "}
                  {labels.cluster(direction.target.cluster)} ·{" "}
                  {routeNames[direction.kind]}
                </p>
              </div>
              <button
                type="button"
                className="netobs-btn"
                aria-pressed={reversed}
                onClick={() => setReversed(!reversed)}
              >
                <ArrowLeftRight size={15} aria-hidden="true" />
                {zh ? "查看反向" : "Reverse direction"}
              </button>
            </header>
            <dl className="station-pair-metrics">
              <div>
                <dt>{zh ? "端到端 HTTP RTT" : "End-to-end HTTP RTT"}</dt>
                <dd>{probe(direction.probe)}</dd>
              </div>
              <div>
                <dt>{zh ? "TCP 建连" : "TCP connect"}</dt>
                <dd>
                  {!direction.probe?.stale &&
                  direction.probe?.connectMs !== undefined
                    ? rtt(direction.probe.connectMs)
                    : "—"}
                </dd>
              </div>
              <div>
                <dt>{zh ? "丢包率" : "Packet loss"}</dt>
                <dd>{zh ? "未采集" : "Not measured"}</dd>
              </div>
              <div>
                <dt>{zh ? "探测时间" : "Probe time"}</dt>
                <dd>{stamp(direction.probe?.observedAt)}</dd>
              </div>
            </dl>
            <StationRouteGraph
              source={directionSource}
              routes={[direction]}
              selected={direction}
              labelCluster={labels.cluster}
              formatRate={(rate) => bytes(rate, "/s")}
              formatRtt={rtt}
              zh={zh}
              paused={paused}
            />
            <section
              className="station-segments"
              aria-label={zh ? "WireGuard 分段" : "WireGuard segments"}
            >
              <h4>{zh ? "WireGuard 分段" : "WireGuard segments"}</h4>
              {!direction.segments.length && (
                <p className="station-muted">
                  {zh ? "暂无分段观测" : "No segment observations"}
                </p>
              )}
              {direction.segments.map(({ source: from, target: to, path }) => {
                const { upload, download } = path ? stationLinkRates(path) : {};
                return (
                  <div className="station-segment" key={to.id}>
                    <div className="station-segment-name">
                      <strong>
                        {from.node} → {to.node}
                      </strong>
                      <small>
                        {path?.wireguardPeer
                          ? path.stale
                            ? zh
                              ? "对端上报已过期"
                              : "Peer report stale"
                            : zh
                              ? "对端已上报"
                              : "Peer reported"
                          : zh
                            ? "未见对端上报"
                            : "No peer report"}
                      </small>
                    </div>
                    <dl className="station-segment-metrics">
                      <div>
                        <dt>HTTP RTT</dt>
                        <dd>{probe(path)}</dd>
                      </div>
                      <div>
                        <dt>{zh ? "上传" : "Upload"}</dt>
                        <dd>
                          {bytes(upload, "/s")}
                          <small>
                            {bytes(path?.sentBytes)} {zh ? "累计" : "total"}
                          </small>
                        </dd>
                      </div>
                      <div>
                        <dt>{zh ? "下载" : "Download"}</dt>
                        <dd>
                          {bytes(download, "/s")}
                          <small>
                            {bytes(path?.receivedBytes)} {zh ? "累计" : "total"}
                          </small>
                        </dd>
                      </div>
                      <div>
                        <dt>{zh ? "最近握手" : "Last handshake"}</dt>
                        <dd>
                          {stamp(path?.latestHandshake)}
                          <small>
                            {zh ? "上报" : "Reported"} {stamp(path?.observedAt)}
                          </small>
                        </dd>
                      </div>
                    </dl>
                    <div className="station-segment-trend">
                      <StationTrend
                        key={from.id}
                        samples={stationSegmentTrend(trends, from.id, to.id)}
                        now={trendNow}
                        zh={zh}
                        formatRate={(rate) => bytes(rate, "/s")}
                        formatRtt={rtt}
                      />
                    </div>
                  </div>
                );
              })}
            </section>
            <p className="station-route-note">
              {zh
                ? "端到端探测由来源独立发起。分段速率按起点的 WireGuard 对端计数计算，共享中继可能包含其他节点的流量。"
                : "The source probes the destination independently. Segment rates use the starting peer’s WireGuard counters. Shared relays can carry other nodes’ traffic."}
            </p>
          </section>
        )}
      </div>
    </div>
  );
}
