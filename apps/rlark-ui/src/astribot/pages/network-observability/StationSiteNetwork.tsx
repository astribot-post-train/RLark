import { useMemo, useState } from "react";
import {
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  Network,
  Server,
} from "lucide-react";
import type {
  StationMember,
  stationClusterLabels,
} from "../../lib/stationOverview";
import type { StationTelemetryPath } from "../../lib/stationTelemetry";
import type { StationNodeSelection } from "./StationMap";
import {
  stationLinkStatuses,
  stationSiteFlowPage,
  stationSiteFlowPageSize,
  stationSiteNetwork,
} from "./stationMap";
import "./station-site-network.css";

export function StationSiteNetwork({
  site,
  headingID,
  inventory,
  scope,
  paths,
  labels,
  zh,
  back,
  inspect,
  formatRate,
  formatRtt,
}: {
  site: string;
  headingID: string;
  inventory: StationMember[];
  scope: StationMember[];
  paths: StationTelemetryPath[];
  labels: ReturnType<typeof stationClusterLabels>;
  zh: boolean;
  back: () => void;
  inspect: (selection: StationNodeSelection) => void;
  formatRate: (value: number, zh: boolean) => string;
  formatRtt: (value: number) => string;
}) {
  const id = headingID;
  const [activeID, setActiveID] = useState("");
  const [query, setQuery] = useState("");
  const [peerQuery, setPeerQuery] = useState("");
  const [flowPages, setFlowPages] = useState({ inbound: 0, outbound: 0 });
  const nodes = useMemo(
    () => stationSiteNetwork(site, inventory, paths, scope),
    [site, inventory, paths, scope],
  );
  const members = useMemo(
    () => new Map(inventory.map((node) => [node.id, node])),
    [inventory],
  );
  const active = nodes.find((node) => node.id === activeID) ?? nodes[0];
  const filtered = nodes.filter((node) => {
    const term = query.trim().toLocaleLowerCase();
    return `${node.id} ${labels.cluster(node.cluster)}`
      .toLocaleLowerCase()
      .includes(term);
  });
  const relays = nodes.filter((node) => node.isRelay).length;
  const noSample = zh ? "无样本" : "No sample";

  return (
    <section className="station-site-network" aria-labelledby={id}>
      <header className="station-site-heading">
        <div>
          <h3 id={id} tabIndex={-1}>
            {labels.site(site)}
          </h3>
          <p>
            {zh
              ? `${nodes.length} 个已接入节点 · ${relays} 个网关或中继`
              : `${nodes.length} enrolled nodes · ${relays} gateways or relays`}
          </p>
        </div>
        <button type="button" onClick={back}>
          <ChevronUp size={15} aria-hidden="true" />
          {zh ? "收起站点网络" : "Collapse site network"}
        </button>
      </header>
      {!active ? (
        <p className="station-site-empty">
          {zh ? "此站点暂无已接入节点。" : "This site has no enrolled nodes."}
        </p>
      ) : (
        <div className="station-site-workspace">
          <section
            className="station-site-roster"
            aria-labelledby={`${id}-nodes`}
          >
            <h4 id={`${id}-nodes`}>{zh ? "节点分布" : "Site nodes"}</h4>
            <input
              type="search"
              aria-label={zh ? "筛选站内节点" : "Filter site nodes"}
              placeholder={zh ? "搜索节点或集群" : "Search nodes or clusters"}
              value={query}
              onChange={(event) => setQuery(event.target.value)}
            />
            {filtered.length ? (
              <ul>
                {filtered.map((node) => (
                  <li key={node.id}>
                    <button
                      type="button"
                      aria-pressed={node.id === active.id}
                      onClick={() => {
                        if (node.id === active.id) return;
                        setActiveID(node.id);
                        setPeerQuery("");
                        setFlowPages({ inbound: 0, outbound: 0 });
                      }}
                      title={node.id}
                    >
                      {node.isRelay ? (
                        <Network size={17} aria-hidden="true" />
                      ) : (
                        <Server size={17} aria-hidden="true" />
                      )}
                      <span>
                        <strong>{node.node}</strong>
                        <small>
                          {labels.cluster(node.cluster)}
                          {node.isRelay &&
                            (zh ? " · 网关 / 中继" : " · Gateway / relay")}
                        </small>
                        <small>
                          {zh
                            ? `站内 ${node.localPeers} · 站外 ${node.externalPeers}`
                            : `${node.localPeers} on-site · ${node.externalPeers} off-site`}
                        </small>
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            ) : (
              <p>{zh ? "没有匹配的节点。" : "No matching nodes."}</p>
            )}
          </section>
          <section
            className="station-site-inspector"
            aria-labelledby={`${id}-active`}
          >
            {(peerQuery ||
              Math.max(active.inbound.length, active.outbound.length) >
                stationSiteFlowPageSize) && (
              <div className="station-site-flow-controls">
                <input
                  type="search"
                  aria-label={zh ? "筛选流向对端" : "Filter traffic peers"}
                  placeholder={zh ? "搜索流向对端" : "Search traffic peers"}
                  value={peerQuery}
                  onChange={(event) => {
                    setPeerQuery(event.target.value);
                    setFlowPages({ inbound: 0, outbound: 0 });
                  }}
                />
              </div>
            )}
            <div className="station-site-flow-origin">
              <span>{zh ? "节点流向" : "Node traffic"}</span>
              <h4 id={`${id}-active`}>
                {active.isRelay ? (
                  <Network size={16} aria-hidden="true" />
                ) : (
                  <Server size={16} aria-hidden="true" />
                )}
                {active.node}
              </h4>
            </div>
            <div className="station-site-directions">
              {(["inbound", "outbound"] as const).map((direction) => {
                const outgoing = direction === "outbound";
                const title = outgoing
                  ? zh
                    ? "出站 · 发往"
                    : "Outbound to"
                  : zh
                    ? "入站 · 来自"
                    : "Inbound from";
                const flows = active[direction];
                const { visible, total, page, lastPage, start } =
                  stationSiteFlowPage(
                    flows,
                    direction,
                    peerQuery,
                    flowPages[direction],
                  );
                return (
                  <section
                    key={direction}
                    data-direction={direction}
                    className="station-site-direction"
                    aria-labelledby={`${id}-${direction}`}
                  >
                    <h5 id={`${id}-${direction}`}>
                      {title}
                      <span>
                        {peerQuery.trim()
                          ? `${total} / ${flows.length}`
                          : flows.length}
                      </span>
                    </h5>
                    {visible.length ? (
                      <ul>
                        {visible.map(
                          ({ source, destination, rate, rttMs, tone }) => {
                            const peerID = outgoing ? destination : source;
                            const peer = members.get(peerID);
                            const name = peer?.node ?? peerID;
                            const location = peer
                              ? peer.site === site
                                ? zh
                                  ? "站内"
                                  : "On-site"
                                : labels.site(peer.site)
                              : zh
                                ? "对端站点未解析"
                                : "Unresolved peer site";
                            const status =
                              tone === "down"
                                ? zh
                                  ? "探测失败"
                                  : "Probe failed"
                                : tone === "stale"
                                  ? stationLinkStatuses.stale[zh ? 0 : 1]
                                  : noSample;
                            const endpoint = (
                              <>
                                <strong>{name}</strong>
                                <small>{location}</small>
                              </>
                            );
                            return (
                              <li key={peerID} className="station-site-branch">
                                {peer ? (
                                  <button
                                    className="station-site-endpoint"
                                    type="button"
                                    title={peerID}
                                    onClick={() =>
                                      inspect({
                                        source: active.id,
                                        target: peerID,
                                        reverse: !outgoing,
                                      })
                                    }
                                    aria-label={
                                      zh
                                        ? `查看与 ${name} 的${outgoing ? "出站" : "入站"}路径`
                                        : `Inspect the ${direction} path with ${name}`
                                    }
                                  >
                                    {endpoint}
                                  </button>
                                ) : (
                                  <span className="station-site-endpoint">
                                    {endpoint}
                                  </span>
                                )}
                                <div
                                  className="station-site-branch-reading"
                                  data-tone={tone}
                                >
                                  <span className="station-site-branch-rate">
                                    <span className="sr-only">
                                      {zh ? "速率 " : "Rate "}
                                    </span>
                                    {rate === undefined
                                      ? noSample
                                      : formatRate(rate, zh)}
                                  </span>
                                  <i aria-hidden="true" />
                                  <small className="station-site-branch-rtt">
                                    HTTP RTT{" "}
                                    {rttMs === undefined
                                      ? status
                                      : formatRtt(rttMs)}
                                  </small>
                                </div>
                              </li>
                            );
                          },
                        )}
                      </ul>
                    ) : (
                      <p>
                        {flows.length
                          ? zh
                            ? "没有匹配的对端。"
                            : "No matching peers."
                          : zh
                            ? "暂无此方向的观测。"
                            : "No observations in this direction."}
                      </p>
                    )}
                    {lastPage > 0 && (
                      <nav
                        className="station-site-flow-pager"
                        aria-label={title}
                      >
                        <span aria-live="polite">
                          {start + 1}–{start + visible.length} / {total}
                        </span>
                        <div>
                          <button
                            type="button"
                            aria-label={zh ? "上一页" : "Previous page"}
                            disabled={page === 0}
                            onClick={() =>
                              setFlowPages({
                                ...flowPages,
                                [direction]: page - 1,
                              })
                            }
                          >
                            <ChevronLeft size={15} aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            aria-label={zh ? "下一页" : "Next page"}
                            disabled={page === lastPage}
                            onClick={() =>
                              setFlowPages({
                                ...flowPages,
                                [direction]: page + 1,
                              })
                            }
                          >
                            <ChevronRight size={15} aria-hidden="true" />
                          </button>
                        </div>
                      </nav>
                    )}
                  </section>
                );
              })}
            </div>
            <p className="station-site-note">
              {zh
                ? "速率来自 WireGuard 对端计数，共享流量显示在中继上。HTTP RTT 按探测方向显示。"
                : "Rates use WireGuard peer counters. Shared traffic appears on its relay. HTTP RTT follows the probe direction."}
            </p>
          </section>
        </div>
      )}
    </section>
  );
}
