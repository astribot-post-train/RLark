import { useMemo, useState } from "react";
import { ChevronUp } from "lucide-react";
import { bilingual } from "../../i18n";
import type { StationMember, stationClusterLabels } from "../../lib/stationOverview";
import type { StationTelemetryPath } from "../../lib/stationTelemetry";
import { NodeIcon } from "./NodeIcon";
import { stationSiteNetwork, type SiteNode } from "./siteFlows";
import type { StationNodeSelection } from "./stationMap";
import { StationNodeFlows } from "./StationNodeFlows";
import "./station-site-network.css";

type ClusterLabels = ReturnType<typeof stationClusterLabels>;

function RosterButton({ node, active, labels, zh, onPick }: {
  node: SiteNode;
  active: boolean;
  labels: ClusterLabels;
  zh: boolean;
  onPick: (id: string) => void;
}) {
  const t = bilingual(zh);
  return (
    <button type="button" aria-pressed={active} onClick={() => onPick(node.id)} title={node.id}>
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
  );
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
              <RosterButton
                node={node}
                active={node.id === activeID}
                labels={labels}
                zh={zh}
                onPick={onPick}
              />
            </li>
          ))}
        </ul>
      ) : (
        <p>{t("没有匹配的节点。", "No matching nodes.")}</p>
      )}
    </section>
  );
}

function SiteHeading({ title, nodes, headingID, zh, back }: {
  title: string;
  nodes: SiteNode[];
  headingID: string;
  zh: boolean;
  back: () => void;
}) {
  const t = bilingual(zh);
  const relays = nodes.filter((node) => node.isRelay).length;
  return (
    <header className="station-site-heading">
      <div>
        <h3 id={headingID} tabIndex={-1}>
          {title}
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

  return (
    <section className="station-site-network" aria-labelledby={headingID}>
      <SiteHeading title={labels.site(site)} nodes={nodes} headingID={headingID} zh={zh} back={back} />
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
          <StationNodeFlows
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
