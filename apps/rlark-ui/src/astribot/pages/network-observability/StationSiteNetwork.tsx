import { useMemo, useState } from "react";
import {
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  Network,
  Server,
} from "lucide-react";
import { bilingual } from "../../i18n";
import type {
  StationMember,
  stationClusterLabels,
} from "../../lib/stationOverview";
import type { StationTelemetryPath } from "../../lib/stationTelemetry";
import {
  stationSiteFlowPage,
  stationSiteFlowPageSize,
  stationSiteNetwork,
  type FlowDirection,
  type SiteFlow,
  type SiteNode,
} from "./siteFlows";
import type { StationNodeSelection } from "./StationMap";
import {
  formatByteRate,
  formatRttMs,
  linkWords,
  probeFailedLabel,
  stationLinkStatuses,
  type LabelPair,
  type StationMapTone,
} from "./stationMap";
import "./station-site-network.css";

type ClusterLabels = ReturnType<typeof stationClusterLabels>;

const directionTitles: Record<FlowDirection, LabelPair> = {
  outbound: ["出站 · 发往", "Outbound to"],
  inbound: ["入站 · 来自", "Inbound from"],
};

const emptyFlowLabels: Record<"filtered" | "none", LabelPair> = {
  filtered: ["没有匹配的对端。", "No matching peers."],
  none: ["暂无此方向的观测。", "No observations in this direction."],
};

function NodeIcon({ relay, size }: { relay: boolean; size: number }) {
  const Icon = relay ? Network : Server;
  return <Icon size={size} aria-hidden="true" />;
}

function SiteRoster({
  nodes,
  activeID,
  headingID,
  labels,
  zh,
  onPick,
}: {
  nodes: SiteNode[];
  activeID: string;
  headingID: string;
  labels: ClusterLabels;
  zh: boolean;
  onPick: (id: string) => void;
}) {
  const t = bilingual(zh);
  const [query, setQuery] = useState("");
  const term = query.trim().toLocaleLowerCase();
  const filtered = nodes.filter((node) =>
    `${node.id} ${labels.cluster(node.cluster)}`.toLocaleLowerCase().includes(term),
  );
  return (
    <section className="station-site-roster" aria-labelledby={headingID}>
      <h4 id={headingID}>{t("节点分布", "Site nodes")}</h4>
      <input
        type="search"
        aria-label={t("筛选站内节点", "Filter site nodes")}
        placeholder={t("搜索节点或集群", "Search nodes or clusters")}
        value={query}
        onChange={(event) => setQuery(event.target.value)}
      />
      {filtered.length ? (
        <ul>
          {filtered.map((node) => (
            <li key={node.id}>
              <button
                type="button"
                aria-pressed={node.id === activeID}
                onClick={() => onPick(node.id)}
                title={node.id}
              >
                <NodeIcon relay={node.isRelay} size={17} />
                <span>
                  <strong>{node.node}</strong>
                  <small>
                    {labels.cluster(node.cluster)}
                    {node.isRelay && t(" · 网关 / 中继", " · Gateway / relay")}
                  </small>
                  <small>
                    {t(
                      `站内 ${node.localPeers} · 站外 ${node.externalPeers}`,
                      `${node.localPeers} on-site · ${node.externalPeers} off-site`,
                    )}
                  </small>
                </span>
              </button>
            </li>
          ))}
        </ul>
      ) : (
        <p>{t("没有匹配的节点。", "No matching nodes.")}</p>
      )}
    </section>
  );
}

/** What a flow shows in place of a round trip it has none of. */
function missingRttLabel(tone: StationMapTone | undefined): LabelPair {
  if (tone === "down") return probeFailedLabel;
  return tone === "stale" ? stationLinkStatuses.stale : linkWords.noSample;
}

function FlowRow({
  flow: { rate, rttMs, tone },
  peerID,
  name,
  location,
  inspectLabel,
  zh,
  onInspect,
}: {
  flow: SiteFlow;
  peerID: string;
  name: string;
  location: string;
  inspectLabel: string;
  zh: boolean;
  // Absent for a peer that is no enrolled node, which has no path to show.
  onInspect?: () => void;
}) {
  const t = bilingual(zh);
  const endpoint = (
    <>
      <strong>{name}</strong>
      <small>{location}</small>
    </>
  );
  return (
    <li className="station-site-branch">
      {onInspect ? (
        <button
          className="station-site-endpoint"
          type="button"
          title={peerID}
          onClick={onInspect}
          aria-label={inspectLabel}
        >
          {endpoint}
        </button>
      ) : (
        <span className="station-site-endpoint">{endpoint}</span>
      )}
      <div className="station-site-branch-reading" data-tone={tone}>
        <span className="station-site-branch-rate">
          <span className="sr-only">{t("速率 ", "Rate ")}</span>
          {rate === undefined ? t(...linkWords.noSample) : formatByteRate(rate, zh)}
        </span>
        <i aria-hidden="true" />
        <small className="station-site-branch-rtt">
          HTTP RTT{" "}
          {rttMs === undefined ? t(...missingRttLabel(tone)) : formatRttMs(rttMs, zh)}
        </small>
      </div>
    </li>
  );
}

function FlowPager({
  label,
  range,
  page,
  lastPage,
  zh,
  onPage,
}: {
  label: string;
  range: string;
  page: number;
  lastPage: number;
  zh: boolean;
  onPage: (page: number) => void;
}) {
  const t = bilingual(zh);
  return (
    <nav className="station-site-flow-pager" aria-label={label}>
      <span aria-live="polite">{range}</span>
      <div>
        <button
          type="button"
          aria-label={t("上一页", "Previous page")}
          disabled={page === 0}
          onClick={() => onPage(page - 1)}
        >
          <ChevronLeft size={15} aria-hidden="true" />
        </button>
        <button
          type="button"
          aria-label={t("下一页", "Next page")}
          disabled={page === lastPage}
          onClick={() => onPage(page + 1)}
        >
          <ChevronRight size={15} aria-hidden="true" />
        </button>
      </div>
    </nav>
  );
}

function FlowList({
  active,
  direction,
  members,
  peerQuery,
  requestedPage,
  headingID,
  labels,
  zh,
  onPage,
  inspect,
}: {
  active: SiteNode;
  direction: FlowDirection;
  members: Map<string, StationMember>;
  peerQuery: string;
  requestedPage: number;
  headingID: string;
  labels: ClusterLabels;
  zh: boolean;
  onPage: (page: number) => void;
  inspect: (selection: StationNodeSelection) => void;
}) {
  const t = bilingual(zh);
  const outgoing = direction === "outbound";
  const title = t(...directionTitles[direction]);
  const flows = active[direction];
  const { visible, total, page, lastPage, start } = stationSiteFlowPage(
    flows,
    direction,
    peerQuery,
    requestedPage,
  );
  const locationOf = (peer?: StationMember) => {
    if (!peer) return t("对端站点未解析", "Unresolved peer site");
    return peer.site === active.site ? t("站内", "On-site") : labels.site(peer.site);
  };
  return (
    <section
      data-direction={direction}
      className="station-site-direction"
      aria-labelledby={headingID}
    >
      <h5 id={headingID}>
        {title}
        <span>{peerQuery.trim() ? `${total} / ${flows.length}` : flows.length}</span>
      </h5>
      {visible.length ? (
        <ul>
          {visible.map((flow) => {
            const peerID = outgoing ? flow.destination : flow.source;
            const peer = members.get(peerID);
            const name = peer?.node ?? peerID;
            return (
              <FlowRow
                key={peerID}
                flow={flow}
                peerID={peerID}
                name={name}
                location={locationOf(peer)}
                inspectLabel={t(
                  `查看与 ${name} 的${linkWords[direction][0]}路径`,
                  `Inspect the ${direction} path with ${name}`,
                )}
                zh={zh}
                onInspect={
                  peer &&
                  (() => inspect({ source: active.id, target: peerID, reverse: !outgoing }))
                }
              />
            );
          })}
        </ul>
      ) : (
        <p>{t(...emptyFlowLabels[flows.length ? "filtered" : "none"])}</p>
      )}
      {lastPage > 0 && (
        <FlowPager
          label={title}
          range={`${start + 1}–${start + visible.length} / ${total}`}
          page={page}
          lastPage={lastPage}
          zh={zh}
          onPage={onPage}
        />
      )}
    </section>
  );
}

function NodeFlows({
  active,
  inventory,
  headingID,
  labels,
  zh,
  inspect,
}: {
  active: SiteNode;
  inventory: StationMember[];
  headingID: string;
  labels: ClusterLabels;
  zh: boolean;
  inspect: (selection: StationNodeSelection) => void;
}) {
  const t = bilingual(zh);
  const [peerQuery, setPeerQuery] = useState("");
  const [pages, setPages] = useState({ inbound: 0, outbound: 0 });
  const members = useMemo(
    () => new Map(inventory.map((node) => [node.id, node])),
    [inventory],
  );
  const longest = Math.max(active.inbound.length, active.outbound.length);
  return (
    <section className="station-site-inspector" aria-labelledby={`${headingID}-active`}>
      {(peerQuery || longest > stationSiteFlowPageSize) && (
        <div className="station-site-flow-controls">
          <input
            type="search"
            aria-label={t("筛选流向对端", "Filter traffic peers")}
            placeholder={t("搜索流向对端", "Search traffic peers")}
            value={peerQuery}
            onChange={(event) => {
              setPeerQuery(event.target.value);
              setPages({ inbound: 0, outbound: 0 });
            }}
          />
        </div>
      )}
      <div className="station-site-flow-origin">
        <span>{t("节点流向", "Node traffic")}</span>
        <h4 id={`${headingID}-active`}>
          <NodeIcon relay={active.isRelay} size={16} />
          {active.node}
        </h4>
      </div>
      <div className="station-site-directions">
        {(["inbound", "outbound"] as const).map((direction) => (
          <FlowList
            key={direction}
            active={active}
            direction={direction}
            members={members}
            peerQuery={peerQuery}
            requestedPage={pages[direction]}
            headingID={`${headingID}-${direction}`}
            labels={labels}
            zh={zh}
            onPage={(page) => setPages({ ...pages, [direction]: page })}
            inspect={inspect}
          />
        ))}
      </div>
      <p className="station-site-note">
        {t(
          "速率来自 WireGuard 对端计数，共享流量显示在中继上。HTTP RTT 按探测方向显示。",
          "Rates use WireGuard peer counters. Shared traffic appears on its relay. HTTP RTT follows the probe direction.",
        )}
      </p>
    </section>
  );
}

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
}: {
  site: string;
  headingID: string;
  inventory: StationMember[];
  scope: StationMember[];
  paths: StationTelemetryPath[];
  labels: ClusterLabels;
  zh: boolean;
  back: () => void;
  inspect: (selection: StationNodeSelection) => void;
}) {
  const t = bilingual(zh);
  const [activeID, setActiveID] = useState("");
  const nodes = useMemo(
    () => stationSiteNetwork(site, inventory, paths, scope),
    [site, inventory, paths, scope],
  );
  const active = nodes.find((node) => node.id === activeID) ?? nodes[0];
  const relays = nodes.filter((node) => node.isRelay).length;

  return (
    <section className="station-site-network" aria-labelledby={headingID}>
      <header className="station-site-heading">
        <div>
          <h3 id={headingID} tabIndex={-1}>
            {labels.site(site)}
          </h3>
          <p>
            {t(
              `${nodes.length} 个已接入节点 · ${relays} 个网关或中继`,
              `${nodes.length} enrolled nodes · ${relays} gateways or relays`,
            )}
          </p>
        </div>
        <button type="button" onClick={back}>
          <ChevronUp size={15} aria-hidden="true" />
          {t("收起站点网络", "Collapse site network")}
        </button>
      </header>
      {!active ? (
        <p className="station-site-empty">
          {t("此站点暂无已接入节点。", "This site has no enrolled nodes.")}
        </p>
      ) : (
        <div className="station-site-workspace">
          <SiteRoster
            nodes={nodes}
            activeID={active.id}
            headingID={`${headingID}-nodes`}
            labels={labels}
            zh={zh}
            onPick={(id) => {
              if (id !== active.id) setActiveID(id);
            }}
          />
          <NodeFlows
            key={activeID}
            active={active}
            inventory={inventory}
            headingID={headingID}
            labels={labels}
            zh={zh}
            inspect={inspect}
          />
        </div>
      )}
    </section>
  );
}
