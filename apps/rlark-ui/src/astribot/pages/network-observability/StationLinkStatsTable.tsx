import type { ReactNode } from "react";
import { bilingual } from "../../i18n";
import { LinkMetricBar } from "./StationLinkDistribution";
import { formatByteRate, formatRttMs, linkWords } from "./linkText";
import type { StationLinkRow } from "./stationMap";

const collapsedRows = 6;

type Props = {
  id: string;
  links: StationLinkRow[];
  expanded: boolean;
  selectedLinkID?: string;
  zh: boolean;
  onSelectLink: (linkID: string) => void;
  onToggleExpand: () => void;
};

function MetricCell({ label, direction, children }: { label: string; direction?: string; children: ReactNode }) {
  return (
    <td role="cell" data-direction={direction}>
      <span className="station-stat-mobile-label" aria-hidden="true">
        {label}
      </span>
      {children}
    </td>
  );
}

function LinkStatsRow({ link, selected, maxTraffic, maxRtt, rttLabel, zh, onSelectLink }: {
  link: StationLinkRow;
  selected: boolean;
  maxTraffic: number;
  maxRtt: number;
  rttLabel: string;
  zh: boolean;
  onSelectLink: (linkID: string) => void;
}) {
  const t = bilingual(zh);
  const { edge, sites, label, maxRttMs } = link;
  return (
    <tr role="row" data-selected={selected}>
      <th scope="row">
        <button
          type="button"
          data-tone={edge.tone}
          aria-label={label}
          onClick={() => onSelectLink(edge.id)}
        >
          <i aria-hidden="true" />
          <span>
            {sites[0]}
            <small>{sites[1]}</small>
          </span>
        </button>
      </th>
      {(["outbound", "inbound"] as const).map((direction) => (
        <MetricCell key={direction} label={t(...linkWords[direction])} direction={direction}>
          <LinkMetricBar
            value={link[direction]}
            max={maxTraffic}
            text={formatByteRate(link[direction], zh)}
            zh={zh}
          />
        </MetricCell>
      ))}
      <MetricCell label={rttLabel}>
        <LinkMetricBar value={maxRttMs} max={maxRtt} text={formatRttMs(maxRttMs, zh)} zh={zh} />
      </MetricCell>
    </tr>
  );
}

export function StationLinkStatsTable({
  id,
  links,
  expanded,
  selectedLinkID,
  zh,
  onSelectLink,
  onToggleExpand,
}: Props) {
  if (!links.length) return null;
  const t = bilingual(zh);
  const visible = expanded ? links : links.slice(0, collapsedRows);
  const maxTraffic = Math.max(0, ...links.flatMap(({ outbound, inbound }) => [outbound ?? 0, inbound ?? 0]));
  const maxRtt = Math.max(0, ...links.map(({ maxRttMs }) => maxRttMs ?? 0));
  const rttLabel = t("最高 HTTP RTT", "Highest HTTP RTT");

  return (
    <section className="station-link-stats" aria-labelledby={`${id}-link-stats`}>
      <h3 id={`${id}-link-stats`} tabIndex={-1}>
        {t("站间链路统计", "Inter-site link statistics")}
      </h3>
      <table role="table" aria-labelledby={`${id}-link-stats`}>
        <thead role="rowgroup">
          <tr role="row">
            <th scope="col">{t("站点链路", "Site link")}</th>
            <th scope="col">{t(...linkWords.outbound)}</th>
            <th scope="col">{t(...linkWords.inbound)}</th>
            <th scope="col">{rttLabel}</th>
          </tr>
        </thead>
        <tbody role="rowgroup">
          {visible.map((link) => (
            <LinkStatsRow
              key={link.edge.id}
              link={link}
              selected={link.edge.id === selectedLinkID}
              maxTraffic={maxTraffic}
              maxRtt={maxRtt}
              rttLabel={rttLabel}
              zh={zh}
              onSelectLink={onSelectLink}
            />
          ))}
        </tbody>
      </table>
      {links.length > collapsedRows && (
        <button
          type="button"
          className="station-stat-toggle"
          aria-expanded={expanded}
          onClick={onToggleExpand}
        >
          {expanded
            ? t("收起链路", "Show fewer links")
            : t(`展开全部 ${links.length} 条`, `Show all ${links.length} links`)}
        </button>
      )}
    </section>
  );
}
