import { bilingual } from "../../i18n";
import type { StationMember } from "../../lib/stationOverview";
import { stationLinkDistribution } from "./linkMetrics";
import { formatByteRate, linkWords } from "./linkText";
import type { StationLinkRow } from "./stationMap";

export function LinkMetricBar({
  value,
  max,
  text,
  zh,
}: {
  value: number | undefined;
  max: number;
  text: string;
  zh: boolean;
}) {
  const missing = value === undefined;
  return (
    <div className="station-stat-metric">
      <span className="station-stat-track" data-missing={missing} aria-hidden="true">
        {!missing && <i style={{ width: `${max > 0 ? (value / max) * 100 : 0}%` }} />}
      </span>
      <strong>{missing ? bilingual(zh)(...linkWords.noSample) : text}</strong>
    </div>
  );
}

type SiteTraffic = ReturnType<typeof stationLinkDistribution>[number];

function SiteTrafficTable({
  nodes,
  name,
  maximum,
  zh,
}: {
  nodes: SiteTraffic["nodes"];
  name: string;
  maximum: number;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const measured = nodes.filter(
    (node) => node.outbound !== undefined || node.inbound !== undefined,
  ).length;
  return (
    <div className="station-distribution-site">
      <header>
        <h4>{name}</h4>
        <small>
          {t(
            `${measured}/${nodes.length} 台有流量样本`,
            `${measured}/${nodes.length} nodes sampled`,
          )}
        </small>
      </header>
      <div className="station-distribution-scroll" role="region" tabIndex={0} aria-label={name}>
        <table aria-label={name}>
          <thead>
            <tr>
              <th scope="col">{t("节点", "Node")}</th>
              <th scope="col">{t(...linkWords.outbound)}</th>
              <th scope="col">{t(...linkWords.inbound)}</th>
            </tr>
          </thead>
          <tbody>
            {nodes.map((node) => (
              <tr key={node.id}>
                <th scope="row" title={node.id}>
                  {node.name}
                </th>
                {(["outbound", "inbound"] as const).map((direction) => (
                  <td key={direction}>
                    <LinkMetricBar
                      value={node[direction]}
                      max={maximum}
                      text={formatByteRate(node[direction], zh)}
                      zh={zh}
                    />
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function StationLinkDistribution({
  id,
  link,
  inventory,
  labelSite,
  zh,
}: {
  id: string;
  link: StationLinkRow;
  inventory: StationMember[];
  labelSite: (site: string) => string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const groups = stationLinkDistribution(link.edge, inventory);
  if (link.reversed) groups.reverse();
  const maximum = Math.max(
    0,
    ...groups.flatMap(({ nodes }) =>
      nodes.flatMap(({ outbound, inbound }) => [outbound ?? 0, inbound ?? 0]),
    ),
  );
  return (
    <section className="station-link-distribution" aria-labelledby={id}>
      <h3 id={id} tabIndex={-1}>
        {t("节点流量分布", "Traffic by node")}
      </h3>
      <p>
        {t(
          "使用最新的 WireGuard 对端样本。共享流量显示在中继节点上。",
          "Uses the latest WireGuard peer samples. Shared traffic appears on the relay node.",
        )}
      </p>
      <div className="station-distribution-grid">
        {groups.map(({ site, nodes }) => (
          <SiteTrafficTable
            key={site}
            nodes={nodes}
            name={labelSite(site)}
            maximum={maximum}
            zh={zh}
          />
        ))}
      </div>
    </section>
  );
}
