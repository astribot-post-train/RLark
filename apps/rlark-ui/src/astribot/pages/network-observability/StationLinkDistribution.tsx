import type { stationLinkDistribution } from "./stationMap";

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
  return (
    <div className="station-stat-metric">
      <span
        className="station-stat-track"
        data-missing={value === undefined}
        aria-hidden="true"
      >
        {value !== undefined && (
          <i style={{ width: `${max > 0 ? (value / max) * 100 : 0}%` }} />
        )}
      </span>
      <strong>
        {value === undefined ? (zh ? "无样本" : "No sample") : text}
      </strong>
    </div>
  );
}

export function StationLinkDistribution({
  id,
  groups,
  labelSite,
  zh,
  formatRate,
}: {
  id: string;
  labelSite: (site: string) => string;
  groups: ReturnType<typeof stationLinkDistribution>;
  zh: boolean;
  formatRate: (value: number | undefined, zh: boolean) => string;
}) {
  const maximum = Math.max(
    0,
    ...groups.flatMap(({ nodes }) =>
      nodes.map(({ outbound, inbound }) =>
        Math.max(outbound ?? 0, inbound ?? 0),
      ),
    ),
  );
  return (
    <section className="station-link-distribution" aria-labelledby={id}>
      <h3 id={id} tabIndex={-1}>
        {zh ? "节点流量分布" : "Traffic by node"}
      </h3>
      <p>
        {zh
          ? "使用最新的 WireGuard 对端样本。共享流量显示在中继节点上。"
          : "Uses the latest WireGuard peer samples. Shared traffic appears on the relay node."}
      </p>
      <div className="station-distribution-grid">
        {groups.map(({ site, nodes }) => {
          const measured = nodes.filter(
            (node) => node.outbound !== undefined || node.inbound !== undefined,
          ).length;
          return (
            <div key={site} className="station-distribution-site">
              <header>
                <h4>{labelSite(site)}</h4>
                <small>
                  {zh
                    ? `${measured}/${nodes.length} 台有流量样本`
                    : `${measured}/${nodes.length} nodes sampled`}
                </small>
              </header>
              <div
                className="station-distribution-scroll"
                role="region"
                tabIndex={0}
                aria-label={labelSite(site)}
              >
                <table aria-label={labelSite(site)}>
                  <thead>
                    <tr>
                      <th scope="col">{zh ? "节点" : "Node"}</th>
                      <th scope="col">{zh ? "出站" : "Outbound"}</th>
                      <th scope="col">{zh ? "入站" : "Inbound"}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {nodes.map(({ id, name, outbound, inbound }) => (
                      <tr key={id}>
                        <th scope="row" title={id}>
                          {name}
                        </th>
                        <td>
                          <LinkMetricBar
                            value={outbound}
                            max={maximum}
                            text={formatRate(outbound, zh)}
                            zh={zh}
                          />
                        </td>
                        <td>
                          <LinkMetricBar
                            value={inbound}
                            max={maximum}
                            text={formatRate(inbound, zh)}
                            zh={zh}
                          />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          );
        })}
      </div>
    </section>
  );
}
