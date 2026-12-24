import { useMemo, useState } from "react";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { bilingual, type ZhEn } from "../../i18n";
import type { StationMember, stationClusterLabels } from "../../lib/stationOverview";
import type { StationMapTone } from "./linkMetrics";
import { linkFormatters, linkWords, probeFailedLabel, stationLinkStatuses } from "./linkText";
import { NodeIcon } from "./NodeIcon";
import {
  flowPeer,
  stationSiteFlowPage,
  stationSiteFlowPageSize,
  type FlowDirection,
  type SiteFlow,
  type SiteNode,
} from "./siteFlows";
import type { StationNodeSelection } from "./stationMap";

const directionTitles: Record<FlowDirection, ZhEn> = {
  outbound: ["出站 · 发往", "Outbound to"],
  inbound: ["入站 · 来自", "Inbound from"],
};

const emptyFlowLabels: Record<"filtered" | "none", ZhEn> = {
  filtered: ["没有匹配的对端。", "No matching peers."],
  none: ["暂无此方向的观测。", "No observations in this direction."],
};

type Props = {
  active: SiteNode;
  headingID: string;
  labels: ReturnType<typeof stationClusterLabels>;
  zh: boolean;
  inspect: (selection: StationNodeSelection) => void;
};

/** What a flow shows in place of a round trip it has none of. */
function missingRttLabel(tone: StationMapTone | undefined): ZhEn {
  if (tone === "down") return probeFailedLabel;
  return tone === "stale" ? stationLinkStatuses.stale : linkWords.noSample;
}

function FlowReading({ flow, zh }: { flow: SiteFlow; zh: boolean }) {
  const t = bilingual(zh);
  const { rate, rtt } = linkFormatters(zh);
  const { tone } = flow;
  return (
    <div className="station-site-branch-reading" data-tone={tone}>
      <span className="station-site-branch-rate">
        <span className="sr-only">{t("速率 ", "Rate ")}</span>
        {rate(flow.rate, t(...linkWords.noSample))}
      </span>
      <i aria-hidden="true" />
      <small className="station-site-branch-rtt">
        HTTP RTT {rtt(flow.rttMs, t(...missingRttLabel(tone)))}
      </small>
    </div>
  );
}

/** The other end of a flow. A peer that is no enrolled node has no path to show. */
function FlowEndpoint({
  peerID, peer, direction, active, labels, zh, inspect,
}: Omit<Props, "headingID"> & {
  peerID: string;
  peer?: StationMember;
  direction: FlowDirection;
}) {
  const t = bilingual(zh);
  if (!peer) {
    return (
      <span className="station-site-endpoint">
        <strong>{peerID}</strong>
        <small>{t("对端站点未解析", "Unresolved peer site")}</small>
      </span>
    );
  }
  const outgoing = direction === "outbound";
  return (
    <button
      className="station-site-endpoint"
      type="button"
      title={peerID}
      onClick={() => inspect({ source: active.id, target: peerID, reverse: !outgoing })}
      aria-label={t(
        `查看与 ${peer.node} 的${linkWords[direction][0]}路径`,
        `Inspect the ${direction} path with ${peer.node}`,
      )}
    >
      <strong>{peer.node}</strong>
      <small>{peer.site === active.site ? t("站内", "On-site") : labels.site(peer.site)}</small>
    </button>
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
  direction, members, peerQuery, requestedPage, headingID, onPage, ...shared
}: Props & {
  direction: FlowDirection;
  members: Map<string, StationMember>;
  peerQuery: string;
  requestedPage: number;
  onPage: (page: number) => void;
}) {
  const { active, zh } = shared;
  const t = bilingual(zh);
  const title = t(...directionTitles[direction]);
  const flows = active[direction];
  const { visible, total, page, lastPage, start } = stationSiteFlowPage(
    flows,
    direction,
    peerQuery,
    requestedPage,
  );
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
            const peerID = flowPeer(flow, direction);
            return (
              <li className="station-site-branch" key={peerID}>
                <FlowEndpoint {...shared} peerID={peerID} peer={members.get(peerID)} direction={direction} />
                <FlowReading flow={flow} zh={zh} />
              </li>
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

/** What one node of a site sends to and hears from its peers. */
export function StationNodeFlows({ inventory, ...shared }: Props & { inventory: StationMember[] }) {
  const { active, headingID, zh } = shared;
  const t = bilingual(zh);
  const [peerQuery, setPeerQuery] = useState("");
  const [pages, setPages] = useState({ inbound: 0, outbound: 0 });
  const members = useMemo(
    () => new Map(inventory.map((member) => [member.id, member])),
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
            {...shared}
            direction={direction}
            members={members}
            peerQuery={peerQuery}
            requestedPage={pages[direction]}
            headingID={`${headingID}-${direction}`}
            onPage={(page) => setPages({ ...pages, [direction]: page })}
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
