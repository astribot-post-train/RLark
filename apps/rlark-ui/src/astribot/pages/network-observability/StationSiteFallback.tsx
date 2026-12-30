import { Info } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { bilingual } from "../../i18n";
import type { StationMember } from "../../lib/stationOverview";
import { networkObservabilityApi } from "../../network-observability/api";
import {
  siteNetworkApi,
  type SiteNetworkMember,
  type SiteNetworkSite,
  type SiteNetworkView,
} from "../../siteNetworkApi";
import "./StationSiteFallback.css";

// Extended runtime fields that the live Gateway may include alongside the base SiteNetworkView contract.
type ExtendedSite = SiteNetworkSite & {
  reaches?: string[];
  mesh?: boolean;
  relay?: string;
  leavesLocalOnly?: boolean;
  discoveryEnabled?: boolean;
};

type ExtendedSiteNetwork = Omit<SiteNetworkView, "sites"> & {
  sites: ExtendedSite[];
  unreachableCount?: number;
  unreachableTop?: { pair: string; count: number }[];
  registeredNodes?: number;
  onlineNodes?: number;
};

export type FallbackSite = {
  name: string;
  clusters: string[];
  reaches: string[];
  mesh: boolean;
  relay: string;
  discoveryEnabled: boolean;
  memberCount: number;
};

export type UnreachablePairRow = {
  pair: string;
  count: number;
};

export type SiteFallbackModel = {
  registeredNodes: number;
  onlineNodes: number;
  configuredProbes: number;
  pathCount: number;
  sites: FallbackSite[];
  meshCount: number;
  relayCount: number;
  members: SiteNetworkMember[];
  unreachableCount: number;
  unreachablePairs: UnreachablePairRow[];
  fullyConnectedMessage: string;
};

const preferredSiteOrder = [
  "lab",
  "dongguan",
  "dongguan-encode",
  "ksyun",
  "shenzhen",
  "baidu",
  "payton",
  "konbi",
];

function stripNodeSuffix(endpoint: string): string {
  const trimmed = endpoint.trim();
  const slash = trimmed.indexOf("/");
  return slash > 0 ? trimmed.slice(0, slash) : trimmed;
}

export function summarizeUnreachablePairs(
  entries: string[] | undefined,
  cluster = "",
): UnreachablePairRow[] {
  const counts = new Map<string, number>();
  for (const raw of entries ?? []) {
    const parts = raw.split(/\s*(?:→|->)\s*/);
    const pair =
      parts.length === 2
        ? `${stripNodeSuffix(parts[0])} → ${stripNodeSuffix(parts[1])}`
        : raw.trim();
    if (!pair) continue;
    if (cluster && !pair.includes(cluster)) continue;
    counts.set(pair, (counts.get(pair) ?? 0) + 1);
  }
  return [...counts.entries()]
    .map(([pair, count]) => ({ pair, count }))
    .sort((a, b) => b.count - a.count || a.pair.localeCompare(b.pair));
}

export function buildSiteFallbackModel({
  siteNetwork,
  stationMembers,
  cluster = "",
  registeredNodes,
  onlineNodes,
  configuredProbes,
  pathCount,
}: {
  siteNetwork?: ExtendedSiteNetwork | null;
  stationMembers: StationMember[];
  cluster?: string;
  registeredNodes?: number;
  onlineNodes?: number;
  configuredProbes: number;
  pathCount: number;
}): SiteFallbackModel {
  const allMembers: SiteNetworkMember[] =
    siteNetwork?.members && siteNetwork.members.length > 0
      ? siteNetwork.members
      : stationMembers.map((member) => ({
          clusterID: member.cluster,
          nodeName: member.node,
          site: member.site,
          role: member.hub ? "Hub" : "Leaf",
          address: "",
        }));
  const members = cluster
    ? allMembers.filter((member) => member.clusterID === cluster)
    : allMembers;

  let rawSites: ExtendedSite[];
  if (siteNetwork?.sites && siteNetwork.sites.length > 0) {
    rawSites = siteNetwork.sites;
  } else {
    const bySite = new Map<string, Set<string>>();
    for (const member of allMembers) {
      const set = bySite.get(member.site) ?? new Set<string>();
      set.add(member.clusterID);
      bySite.set(member.site, set);
    }
    rawSites = [...bySite.entries()].map(([name, clusters]) => ({
      name,
      clusters: [...clusters],
      reaches: [],
      mesh: false,
      relay: "",
      discoveryEnabled: false,
    }));
  }

  const scopedSites = cluster
    ? rawSites.filter((site) => (site.clusters ?? []).includes(cluster))
    : rawSites;

  const memberCountBySite = new Map<string, number>();
  for (const member of allMembers) {
    memberCountBySite.set(member.site, (memberCountBySite.get(member.site) ?? 0) + 1);
  }

  const sites: FallbackSite[] = scopedSites.map((site) => ({
    name: site.name,
    clusters: site.clusters ?? [],
    reaches: site.reaches ?? [],
    mesh: Boolean(site.mesh),
    relay: site.relay ?? "",
    discoveryEnabled: site.discoveryEnabled ?? Boolean(site.discovery?.enabled),
    memberCount: memberCountBySite.get(site.name) ?? 0,
  }));

  const unreachablePairs =
    siteNetwork?.unreachableTop && siteNetwork.unreachableTop.length > 0
      ? siteNetwork.unreachableTop.filter((row) => !cluster || row.pair.includes(cluster))
      : summarizeUnreachablePairs(siteNetwork?.status?.unreachable, cluster);

  const unreachableCount =
    siteNetwork?.unreachableCount !== undefined && !cluster
      ? siteNetwork.unreachableCount
      : cluster
        ? unreachablePairs.reduce((sum, row) => sum + row.count, 0)
        : siteNetwork?.status?.unreachable?.length ??
          unreachablePairs.reduce((sum, row) => sum + row.count, 0);

  const fullyConnectedMessage =
    siteNetwork?.status?.conditions?.find((cond) => cond.type === "FullyConnected")?.message ?? "";

  const derivedRegistered =
    registeredNodes ??
    siteNetwork?.registeredNodes ??
    Math.max(stationMembers.length, siteNetwork?.status?.members ?? 0, allMembers.length);
  const derivedOnline =
    onlineNodes ??
    siteNetwork?.onlineNodes ??
    (stationMembers.length > 0 ? stationMembers.length : allMembers.length);

  return {
    registeredNodes: derivedRegistered,
    onlineNodes: derivedOnline,
    configuredProbes,
    pathCount,
    sites,
    meshCount: sites.filter((site) => site.mesh).length,
    relayCount: sites.filter((site) => Boolean(site.relay)).length,
    members,
    unreachableCount,
    unreachablePairs,
    fullyConnectedMessage,
  };
}

function SiteTopologySvg({ sites, zh }: { sites: FallbackSite[]; zh: boolean }) {
  const t = bilingual(zh);
  if (sites.length === 0) {
    return (
      <p className="station-fallback-empty">
        {t("暂无声明站点", "No declared sites")}
      </p>
    );
  }

  const orderedNames = [
    ...preferredSiteOrder.filter((name) => sites.some((site) => site.name === name)),
    ...sites
      .map((site) => site.name)
      .filter((name) => !preferredSiteOrder.includes(name))
      .sort((a, b) => a.localeCompare(b)),
  ];

  const cols = 4;
  const colStep = 285;
  const rowStep = 122;
  const padX = 148;
  const padY = 66;
  const rows = Math.ceil(orderedNames.length / cols);
  const width = padX * 2 + (Math.min(cols, orderedNames.length) - 1) * colStep;
  const height = padY * 2 + (rows - 1) * rowStep;

  const coords = new Map<string, { x: number; y: number }>();
  orderedNames.forEach((name, index) => {
    const col = index % cols;
    const row = Math.floor(index / cols);
    coords.set(name, { x: padX + col * colStep, y: padY + row * rowStep });
  });

  const seenEdges = new Set<string>();
  const edges: [{ x: number; y: number }, { x: number; y: number }][] = [];
  for (const site of sites) {
    const from = coords.get(site.name);
    if (!from) continue;
    for (const target of site.reaches) {
      const to = coords.get(target);
      if (!to) continue;
      const key = [site.name, target].sort().join("\0");
      if (seenEdges.has(key)) continue;
      seenEdges.add(key);
      edges.push([from, to]);
    }
  }

  const svgWidth = Math.max(width, 960);

  return (
    <div className="station-fallback-svg-wrap">
      <svg
        className="station-fallback-svg"
        viewBox={`0 0 ${svgWidth} ${height}`}
        role="img"
        aria-label={t(
          `声明站点拓扑图，共 ${sites.length} 个站点`,
          `Declared site topology with ${sites.length} sites`,
        )}
      >
        {edges.map(([a, b], index) => (
          <line
            key={index}
            x1={a.x}
            y1={a.y}
            x2={b.x}
            y2={b.y}
            stroke="var(--accent-solid)"
            strokeWidth="2"
            strokeOpacity="0.55"
          />
        ))}
        {orderedNames.map((name) => {
          const site = sites.find((item) => item.name === name)!;
          const pos = coords.get(name)!;
          const hasRelay = Boolean(site.relay);
          const roleLabel = hasRelay ? "Relay" : site.mesh ? "Mesh" : "Leaf";
          const clusterText = site.clusters.join(", ") || "—";
          const shortCluster =
            clusterText.length > 26 ? `${clusterText.slice(0, 25)}…` : clusterText;
          const memberText = t(
            `${site.memberCount} 核心成员${site.discoveryEnabled ? " · 自动发现" : ""}`,
            `${site.memberCount} core members${site.discoveryEnabled ? " · Discovery" : ""}`,
          );
          return (
            <g key={site.name}>
              <title>{`${site.name}: ${clusterText}`}</title>
              <rect
                x={pos.x - 108}
                y={pos.y - 36}
                width="216"
                height="72"
                rx="12"
                fill="var(--surface-2)"
                stroke={hasRelay ? "var(--accent-solid)" : "var(--border-strong)"}
                strokeWidth={hasRelay ? 1.8 : 1.2}
              />
              <text
                x={pos.x - 92}
                y={pos.y - 10}
                fill="var(--text)"
                fontSize="14"
                fontWeight="700"
              >
                {site.name}
              </text>
              <text
                x={pos.x + 92}
                y={pos.y - 10}
                textAnchor="end"
                fill={hasRelay ? "var(--accent)" : "var(--muted)"}
                fontSize="11"
                fontWeight="600"
              >
                {roleLabel}
              </text>
              <text
                x={pos.x - 92}
                y={pos.y + 11}
                fill="var(--muted)"
                fontSize="11.5"
              >
                {shortCluster}
              </text>
              <text
                x={pos.x - 92}
                y={pos.y + 27}
                fill="var(--text-secondary)"
                fontSize="11"
              >
                {memberText}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}

export function StationSiteFallback({
  zh,
  cluster = "",
  node = "",
  paused = false,
  loading = false,
  stationMembers,
  siteNetwork: initialSiteNetwork,
  configuredProbes: configuredProbesProp,
  registeredNodes: registeredNodesProp,
  onlineNodes: onlineNodesProp,
  pathCount,
}: {
  zh: boolean;
  cluster?: string;
  node?: string;
  paused?: boolean;
  loading?: boolean;
  stationMembers: StationMember[];
  siteNetwork?: ExtendedSiteNetwork | null;
  configuredProbes?: number;
  registeredNodes?: number;
  onlineNodes?: number;
  pathCount: number;
}) {
  const t = bilingual(zh);
  const [fetchedNetwork, setFetchedNetwork] = useState<ExtendedSiteNetwork | null>(null);
  const [overviewCoverage, setOverviewCoverage] = useState<{
    registeredNodes?: number;
    configuredProbes?: number;
  }>({});
  const [fetchingSite, setFetchingSite] = useState(initialSiteNetwork === undefined);

  useEffect(() => {
    if (initialSiteNetwork !== undefined) {
      setFetchingSite(false);
      return;
    }
    if (paused) return;
    let active = true;
    const controller = new AbortController();
    setFetchingSite(true);
    void siteNetworkApi
      .get(controller.signal)
      .then((data) => {
        if (!active) return;
        setFetchedNetwork(data as ExtendedSiteNetwork);
        setFetchingSite(false);
      })
      .catch(() => {
        if (!active || controller.signal.aborted) return;
        setFetchingSite(false);
      });
    return () => {
      active = false;
      controller.abort();
    };
  }, [initialSiteNetwork, paused]);

  useEffect(() => {
    if (registeredNodesProp !== undefined && configuredProbesProp !== undefined) return;
    if (initialSiteNetwork !== undefined) return;
    if (paused) return;
    let active = true;
    const controller = new AbortController();
    void networkObservabilityApi
      .getOverview({ cluster, node }, { signal: controller.signal })
      .then((response) => {
        if (!active) return;
        setOverviewCoverage({
          registeredNodes: response.coverage?.registeredNodes,
          configuredProbes: response.coverage?.configuredProbes,
        });
      })
      .catch(() => undefined);
    return () => {
      active = false;
      controller.abort();
    };
  }, [cluster, node, paused, registeredNodesProp, configuredProbesProp, initialSiteNetwork]);

  const effectiveNetwork = initialSiteNetwork !== undefined ? initialSiteNetwork : fetchedNetwork;
  const effectiveProbes = configuredProbesProp ?? overviewCoverage.configuredProbes ?? 0;
  const effectiveRegistered = registeredNodesProp ?? overviewCoverage.registeredNodes;

  const model = useMemo(
    () =>
      buildSiteFallbackModel({
        siteNetwork: effectiveNetwork,
        stationMembers,
        cluster,
        registeredNodes: effectiveRegistered,
        onlineNodes: onlineNodesProp,
        configuredProbes: effectiveProbes,
        pathCount,
      }),
    [effectiveNetwork, stationMembers, cluster, effectiveRegistered, onlineNodesProp, effectiveProbes, pathCount],
  );

  const isLoading = (loading || fetchingSite) && model.sites.length === 0 && model.members.length === 0;

  return (
    <div className="station-fallback">
      <div className="station-fallback-notice" role="status">
        <Info size={16} aria-hidden="true" />
        <span>
          {zh ? (
            <>
              <strong>真实探针状态：</strong>
              当前 <code>network overview</code> 已注册 <strong>{model.registeredNodes}</strong> 个节点（在线{" "}
              <strong>{model.onlineNodes}</strong> 个），但业务探针数{" "}
              <code>configuredProbes = {model.configuredProbes}</code>、实时路径{" "}
              <code>paths = {model.pathCount}</code>；下方展示的是实际声明的{" "}
              <strong>{model.sites.length}</strong> 个站点、<strong>{model.members.length}</strong>{" "}
              个核心成员与 <strong>{model.unreachableCount}</strong> 条抽样不可达项。
            </>
          ) : (
            <>
              <strong>Probe status:</strong>{" "}
              <code>network overview</code> reports <strong>{model.registeredNodes}</strong> registered nodes (
              <strong>{model.onlineNodes}</strong> online), with{" "}
              <code>configuredProbes = {model.configuredProbes}</code> and{" "}
              <code>paths = {model.pathCount}</code>. Showing <strong>{model.sites.length}</strong> declared
              sites, <strong>{model.members.length}</strong> core members, and{" "}
              <strong>{model.unreachableCount}</strong> sampled unreachable pairs.
            </>
          )}
        </span>
      </div>

      <div className="station-fallback-kpis">
        <div className="station-fallback-kpi">
          <div className="station-fallback-kpi-label">
            <span>{t("观测注册节点", "Registered nodes")}</span>
          </div>
          <div className="station-fallback-kpi-val">
            {model.onlineNodes}
            <small>/ {model.registeredNodes}</small>
          </div>
          <div className="station-fallback-kpi-sub">{t("来源：network overview", "Source: network overview")}</div>
        </div>

        <div className="station-fallback-kpi">
          <div className="station-fallback-kpi-label">
            <span>{t("声明站点", "Declared sites")}</span>
          </div>
          <div className="station-fallback-kpi-val">
            {model.sites.length}
            <small>{t("个站点", "sites")}</small>
          </div>
          <div className="station-fallback-kpi-sub">
            {t(
              `${model.meshCount} 个启用 Mesh · ${model.relayCount} 个带 Relay`,
              `${model.meshCount} Mesh · ${model.relayCount} with Relay`,
            )}
          </div>
        </div>

        <div className="station-fallback-kpi">
          <div className="station-fallback-kpi-label">
            <span>{t("已配置业务探针", "Configured probes")}</span>
          </div>
          <div className="station-fallback-kpi-val">
            {model.configuredProbes}
            <small>{t("条", "probes")}</small>
          </div>
          <div className="station-fallback-kpi-sub">
            {t("待启用以采集实时 RTT/丢包", "Enable probes to collect live RTT / loss")}
          </div>
        </div>

        <div className="station-fallback-kpi">
          <div className="station-fallback-kpi-label">
            <span>{t("不可达条件", "Unreachable pairs")}</span>
            {model.unreachableCount > 0 && (
              <span className="station-fallback-chip is-warn">{t("注意", "Attention")}</span>
            )}
          </div>
          <div className="station-fallback-kpi-val">
            {model.unreachableCount}
            <small>{t("条抽样", "sampled")}</small>
          </div>
          <div className="station-fallback-kpi-sub">
            {model.fullyConnectedMessage ||
              (model.unreachableCount === 0
                ? t("所有声明站点成员可达", "All declared members reachable")
                : "—")}
          </div>
        </div>
      </div>

      <section className="station-fallback-panel" aria-labelledby="station-fallback-topo-heading">
        <div className="station-fallback-panel-head">
          <h3 id="station-fallback-topo-heading">
            {t(
              `真实站点拓扑（${model.sites.length} 站点 / ${model.members.length} 成员）`,
              `Declared site topology (${model.sites.length} sites / ${model.members.length} members)`,
            )}
          </h3>
        </div>
        {isLoading ? (
          <p className="station-fallback-empty" role="status">
            {t("加载站点拓扑…", "Loading site topology…")}
          </p>
        ) : (
          <SiteTopologySvg sites={model.sites} zh={zh} />
        )}
      </section>

      <div className="station-fallback-two-col">
        <section className="station-fallback-panel" aria-labelledby="station-fallback-members-heading">
          <div className="station-fallback-panel-head">
            <h3 id="station-fallback-members-heading">
              {t(`核心网络成员（${model.members.length}）`, `Core network members (${model.members.length})`)}
            </h3>
          </div>
          {model.members.length === 0 ? (
            <p className="station-fallback-empty">
              {isLoading
                ? t("加载核心成员…", "Loading core members…")
                : t("暂无核心网络成员", "No core network members")}
            </p>
          ) : (
            <div className="station-fallback-table-wrap">
              <table className="station-fallback-table">
                <thead>
                  <tr>
                    <th>{t("节点", "Node")}</th>
                    <th>{t("站点", "Site")}</th>
                    <th>{t("角色", "Role")}</th>
                    <th>{t("地址", "Address")}</th>
                  </tr>
                </thead>
                <tbody>
                  {model.members.map((member) => {
                    const isHub = member.role.toLowerCase() === "hub";
                    return (
                      <tr key={`${member.clusterID}/${member.nodeName}`}>
                        <td>
                          <span className="station-fallback-primary">
                            <strong>{member.nodeName}</strong>
                            <small className="station-fallback-mono">{member.clusterID}</small>
                          </span>
                        </td>
                        <td>{member.site}</td>
                        <td>
                          <span className={`station-fallback-chip${isHub ? " is-accent" : ""}`}>
                            {member.role}
                          </span>
                        </td>
                        <td className="station-fallback-mono">{member.address || "—"}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </section>

        <section className="station-fallback-panel" aria-labelledby="station-fallback-unreachable-heading">
          <div className="station-fallback-panel-head">
            <h3 id="station-fallback-unreachable-heading">
              {t("不可达集群对汇总", "Unreachable cluster pairs")}
            </h3>
          </div>
          {model.unreachablePairs.length === 0 ? (
            <p className="station-fallback-empty">
              {isLoading
                ? t("加载连通性摘要…", "Loading reachability summary…")
                : t("所有声明站点成员可达", "All declared site members are reachable")}
            </p>
          ) : (
            <div className="station-fallback-table-wrap">
              <table className="station-fallback-table">
                <thead>
                  <tr>
                    <th>{t("方向（源集群 → 目标集群）", "Direction (source → target)")}</th>
                    <th className="num">{t("抽样条数", "Sampled")}</th>
                  </tr>
                </thead>
                <tbody>
                  {model.unreachablePairs.map((row) => (
                    <tr key={row.pair}>
                      <td className="station-fallback-mono">{row.pair}</td>
                      <td className="num">{row.count}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
