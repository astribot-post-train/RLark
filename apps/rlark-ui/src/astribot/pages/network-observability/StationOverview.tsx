import { ArrowDownLeft, ArrowRight, ArrowUpRight, Search } from "lucide-react";
import { Fragment, useMemo, useState } from "react";
import {
  buildStationOverview,
  stationNodeRoutes,
  type stationClusterLabels,
  type StationNodeRoute,
} from "../../lib/stationOverview";
import type { StationTelemetryPath } from "../../lib/stationTelemetry";
import {
  stationSegmentTrend,
  type StationTrends,
} from "../../lib/stationTrends";
import { StationRouteGraph } from "./StationRouteGraph";
import { StationTrend } from "./StationTrend";
import "./station-overview.css";

const pageSize = 12;

type Props = {
  data: ReturnType<typeof buildStationOverview>;
  labels: ReturnType<typeof stationClusterLabels>;
  trends: StationTrends | undefined;
  trendNow: number;
  zh: boolean;
  loading: boolean;
  paused: boolean;
};

export function StationOverview({
  data,
  labels,
  trends,
  trendNow,
  zh,
  loading,
  paused,
}: Props) {
  const [sourceID, setSourceID] = useState("");
  const [clusterID, setClusterID] = useState("");
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(0);
  const [targetID, setTargetID] = useState("");
  const { sources } = data;
  const source = sources.find((member) => member.id === sourceID) ?? sources[0];
  const routes = useMemo(
    () => (source ? stationNodeRoutes(data, source) : []),
    [data, source],
  );
  const clusters = [...new Set(routes.map(({ target }) => target.cluster))];
  const activeCluster = clusters.includes(clusterID) ? clusterID : "";
  const includesShenzhen = routes.some(
    ({ target }) => target.site === "shenzhen",
  );
  const search = query.trim().toLowerCase();
  const matching = routes.filter(
    ({ target }) =>
      (activeCluster
        ? target.cluster === activeCluster
        : target.site !== "shenzhen") &&
      `${target.id} ${labels.cluster(target.cluster)}`
        .toLowerCase()
        .includes(search),
  );
  const lastPage = Math.max(0, Math.ceil(matching.length / pageSize) - 1);
  const currentPage = Math.min(page, lastPage);
  const visible = matching.slice(
    currentPage * pageSize,
    (currentPage + 1) * pageSize,
  );
  const selected =
    visible.find(({ target }) => target.id === targetID) ??
    visible.find(({ kind }) => kind === "relay" || kind === "direct") ??
    visible[0];
  const fmt = new Intl.NumberFormat(zh ? "zh-CN" : "en", {
    maximumFractionDigits: 3,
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
  const bytes = (value: number, unit: string) => {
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
      <>
        <span data-tone="good">
          {path.responseUs === undefined
            ? zh
              ? "可达"
              : "Reachable"
            : `HTTP ${rtt(path.responseUs / 1000)}`}
        </span>
        {path.connectMs !== undefined && (
          <small>TCP {rtt(path.connectMs)}</small>
        )}
      </>
    );
  };
  const traffic = (
    path: StationTelemetryPath | undefined,
    direction: "upload" | "download",
  ) => {
    if (!path?.wireguardPeer) return "—";
    const delta = direction === "upload" ? path.sentDelta : path.receivedDelta;
    const total = direction === "upload" ? path.sentBytes : path.receivedBytes;
    return (
      <>
        <span>
          {!path.stale && delta !== undefined && path.sampleSeconds
            ? bytes(delta / path.sampleSeconds, "/s")
            : "—"}
        </span>
        {total !== undefined && (
          <small>
            {bytes(total, "")} {zh ? "累计" : "total"}
          </small>
        )}
      </>
    );
  };
  const routeNames: Record<StationNodeRoute["kind"], string> = {
    direct: zh ? "WireGuard 直连对端" : "Direct WireGuard peer",
    relay: zh ? "已知中继 · 两段有上报" : "Declared relay · both hops reported",
    partial: zh
      ? "已知中继 · 分段待确认"
      : "Declared relay · incomplete evidence",
    unknown: zh ? "路径待确认" : "Path unconfirmed",
  };

  return (
    <div className="station-overview">
      <div className="station-route-head">
        <div>
          <h3 id="station-route-title">
            {zh ? "节点到节点的路径" : "Node-to-node paths"}
          </h3>
          <p>
            {zh
              ? "按目标节点查看端到端探测、WireGuard 分段和各段流量。"
              : "See end-to-end probes, WireGuard segments, and traffic for each destination node."}
          </p>
        </div>
        <div className="station-route-filters">
          <label>
            {zh ? "来源节点" : "Source node"}
            <select
              value={source?.id ?? ""}
              disabled={!source}
              onChange={(event) => {
                setSourceID(event.target.value);
                setPage(0);
              }}
            >
              {!source && <option value="">—</option>}
              {sources.map((member) => (
                <option key={member.id} value={member.id}>
                  {member.node} · {labels.cluster(member.cluster)}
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
                setPage(0);
              }}
            >
              <option value="">
                {includesShenzhen
                  ? zh
                    ? "全部常用集群"
                    : "All default clusters"
                  : zh
                    ? "全部集群"
                    : "All clusters"}
              </option>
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
                  setPage(0);
                }}
              />
            </span>
          </label>
        </div>
      </div>
      {source && visible.length > 0 && (
        <StationRouteGraph
          source={source}
          routes={visible}
          selected={selected}
          select={setTargetID}
          labelCluster={labels.cluster}
          formatRate={(rate) => bytes(rate, "/s")}
          formatRtt={rtt}
          zh={zh}
          paused={paused}
        />
      )}
      <div
        className="netobs-table-scroll station-node-scroll"
        tabIndex={0}
        role="region"
        aria-labelledby="station-route-title"
      >
        <table
          className="netobs-table station-node-table"
          aria-labelledby="station-route-title"
        >
          <thead>
            <tr>
              <th scope="col">{zh ? "目标节点" : "Destination"}</th>
              <th scope="col">{zh ? "端到端探测" : "End-to-end probe"}</th>
              <th scope="col">{zh ? "WireGuard 分段" : "WireGuard segment"}</th>
              <th scope="col">{zh ? "分段探测" : "Segment probe"}</th>
              <th scope="col">
                <ArrowUpRight size={14} aria-hidden="true" />
                {zh ? "分段上传" : "Segment upload"}
              </th>
              <th scope="col">
                <ArrowDownLeft size={14} aria-hidden="true" />
                {zh ? "分段下载" : "Segment download"}
              </th>
              <th
                scope="col"
                title={
                  zh
                    ? "从打开页面后收到的上报累积，最多显示近 5 分钟"
                    : "Collected while this page is open, up to the last five minutes"
                }
              >
                {zh ? "近 5 分钟趋势" : "Last 5 minutes"}
              </th>
            </tr>
          </thead>
          {visible.map(({ target, probe: endToEnd, kind, segments }) => {
            const segmentCells = ({
              source: from,
              target: to,
              path,
            }: (typeof segments)[number]) => (
              <>
                <td>
                  <span className="station-hop" title={`${from.id} → ${to.id}`}>
                    {from.node}
                    <ArrowRight size={13} aria-hidden="true" />
                    {to.node}
                  </span>
                  <small data-tone={path?.stale ? "stale" : undefined}>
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
                  {path?.wireguardPeer && (
                    <small>
                      {path.latestHandshake
                        ? `${zh ? "最近握手" : "Last handshake"} ${stamp(path.latestHandshake)}`
                        : zh
                          ? "未上报握手时间"
                          : "No handshake time reported"}
                    </small>
                  )}
                  {path && (
                    <small>
                      {zh ? "上报" : "Reported"} {stamp(path.observedAt)}
                    </small>
                  )}
                </td>
                <td>{probe(path)}</td>
                <td>{traffic(path, "upload")}</td>
                <td>{traffic(path, "download")}</td>
                <td>
                  <StationTrend
                    samples={stationSegmentTrend(trends, from.id, to.id)}
                    now={trendNow}
                    zh={zh}
                    formatRate={(rate) => bytes(rate, "/s")}
                    formatRtt={rtt}
                  />
                </td>
              </>
            );
            return (
              <tbody
                className="station-destination"
                data-selected={selected?.target.id === target.id}
                key={target.id}
              >
                <tr>
                  <th scope="rowgroup" rowSpan={segments.length || 1}>
                    <button
                      type="button"
                      className="station-table-target"
                      aria-pressed={selected?.target.id === target.id}
                      onClick={() => setTargetID(target.id)}
                    >
                      {target.node}
                    </button>
                    <small title={target.cluster}>
                      {labels.cluster(target.cluster)}
                    </small>
                    <small
                      className="station-route-kind"
                      data-tone={kind === "partial" ? "stale" : undefined}
                    >
                      {routeNames[kind]}
                    </small>
                  </th>
                  <td rowSpan={segments.length || 1}>{probe(endToEnd)}</td>
                  {segments.length ? (
                    segmentCells(segments[0])
                  ) : (
                    <td colSpan={5} className="station-muted">
                      {zh ? "暂无分段观测" : "No segment observations"}
                    </td>
                  )}
                </tr>
                {segments.slice(1).map((segment) => (
                  <tr key={segment.target.id}>{segmentCells(segment)}</tr>
                ))}
              </tbody>
            );
          })}
          {!visible.length && (
            <tbody>
              <tr>
                <td colSpan={7} className="station-empty-row" role="status">
                  {loading
                    ? zh
                      ? "加载 Station 上报…"
                      : "Loading Station reports…"
                    : zh
                      ? "没有匹配的目标节点"
                      : "No matching destinations"}
                </td>
              </tr>
            </tbody>
          )}
        </table>
      </div>
      {matching.length > 0 && (
        <div className="netobs-pagination">
          <span>
            {currentPage * pageSize + 1}–
            {Math.min(matching.length, (currentPage + 1) * pageSize)} /{" "}
            {matching.length}
          </span>
          {lastPage > 0 && (
            <Fragment>
              <button
                type="button"
                className="netobs-btn"
                disabled={!currentPage}
                onClick={() => setPage(currentPage - 1)}
              >
                {zh ? "上一页" : "Previous"}
              </button>
              <button
                type="button"
                className="netobs-btn"
                disabled={currentPage >= lastPage}
                onClick={() => setPage(currentPage + 1)}
              >
                {zh ? "下一页" : "Next"}
              </button>
            </Fragment>
          )}
        </div>
      )}
      <p className="station-route-note">
        {zh
          ? "分段来自 WireGuard 对端上报和站点声明的中继。端到端 RTT 来自来源节点独立探测。流量按分段起点统计，网关对端计数包含多条业务路径的流量。"
          : "Segments use WireGuard peer reports and declared Station relays. End-to-end RTT uses an independent source probe. Traffic is measured at the start of each segment. Gateway peer counters can include traffic from several paths."}
      </p>
    </div>
  );
}
