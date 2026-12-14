import { LinkMetricBar } from "./StationLinkDistribution";
import type { EdgeMetricSummary } from "./StationMapCanvas";
import { formatByteRate, type StationMapEdge } from "./stationMap";

type ChartRow = EdgeMetricSummary & { edge: StationMapEdge };

type Props = {
  id: string;
  rows: ChartRow[];
  expanded: boolean;
  selectedEdgeID?: string;
  zh: boolean;
  edgeSites: (edge: StationMapEdge) => string[];
  edgeLabel: (edge: StationMapEdge) => string;
  rtt: (ms?: number) => string;
  onSelectEdge: (edgeID: string) => void;
  onToggleExpand: () => void;
};

export function StationLinkStatsTable({
  id,
  rows,
  expanded,
  selectedEdgeID,
  zh,
  edgeSites,
  edgeLabel,
  rtt,
  onSelectEdge,
  onToggleExpand,
}: Props) {
  if (!rows.length) return null;
  const visible = expanded ? rows : rows.slice(0, 6);
  const maxTraffic = Math.max(0, ...rows.flatMap(({ outbound, inbound }) => [outbound ?? 0, inbound ?? 0]));
  const maxRtt = Math.max(0, ...rows.map(({ maxRttMs }) => maxRttMs ?? 0));
  const outboundLabel = zh ? "出站" : "Outbound";
  const inboundLabel = zh ? "入站" : "Inbound";
  const rttLabel = zh ? "最高 HTTP RTT" : "Highest HTTP RTT";

  return (
    <section className="station-link-stats" aria-labelledby={`${id}-link-stats`}>
      <h3 id={`${id}-link-stats`} tabIndex={-1}>
        {zh ? "站间链路统计" : "Inter-site link statistics"}
      </h3>
      <table role="table" aria-labelledby={`${id}-link-stats`}>
        <thead role="rowgroup">
          <tr role="row">
            <th scope="col">{zh ? "站点链路" : "Site link"}</th>
            <th scope="col">{outboundLabel}</th>
            <th scope="col">{inboundLabel}</th>
            <th scope="col">{rttLabel}</th>
          </tr>
        </thead>
        <tbody role="rowgroup">
          {visible.map(({ edge, outbound, inbound, maxRttMs }) => {
            const [first, second] = edgeSites(edge);
            return (
              <tr role="row" key={edge.id} data-selected={edge.id === selectedEdgeID}>
                <th scope="row">
                  <button
                    type="button"
                    data-tone={edge.tone}
                    aria-label={edgeLabel(edge)}
                    onClick={() => onSelectEdge(edge.id)}
                  >
                    <i aria-hidden="true" />
                    <span>
                      {first}
                      <small>{second}</small>
                    </span>
                  </button>
                </th>
                {([[outboundLabel, outbound, "outbound"], [inboundLabel, inbound, "inbound"]] as const).map(
                  ([title, value, direction]) => (
                    <td role="cell" key={direction} data-direction={direction}>
                      <span className="station-stat-mobile-label" aria-hidden="true">
                        {title}
                      </span>
                      <LinkMetricBar value={value} max={maxTraffic} text={formatByteRate(value, zh)} zh={zh} />
                    </td>
                  ),
                )}
                <td role="cell">
                  <span className="station-stat-mobile-label" aria-hidden="true">
                    {rttLabel}
                  </span>
                  <LinkMetricBar value={maxRttMs} max={maxRtt} text={rtt(maxRttMs)} zh={zh} />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
      {rows.length > 6 && (
        <button
          type="button"
          className="station-stat-toggle"
          aria-expanded={expanded}
          onClick={onToggleExpand}
        >
          {expanded
            ? (zh ? "收起链路" : "Show fewer links")
            : (zh ? `展开全部 ${rows.length} 条` : `Show all ${rows.length} links`)}
        </button>
      )}
    </section>
  );
}
