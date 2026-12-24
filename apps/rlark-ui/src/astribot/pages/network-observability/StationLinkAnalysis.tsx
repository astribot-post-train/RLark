import type { StationMember } from "../../lib/stationOverview";
import type { StationLinkHistory } from "./linkHistory";
import { StationLinkTrends } from "./StationLinkCharts";
import { StationLinkDistribution } from "./StationLinkDistribution";
import { StationLinkStatsTable } from "./StationLinkStatsTable";
import type { StationLinkRow } from "./stationMap";
import type { StationMapIDs } from "./stationMapIDs";
import type { StationMapSelection } from "./useStationMapSelection";

/** Under the map: the open link's trends and nodes, then the figures of every link. An open site takes the trends' place. */
export function StationLinkAnalysis({
  ids,
  links,
  selection,
  history,
  now,
  inventory,
  siteLabel,
  expanded,
  zh,
  onExpand,
}: {
  ids: StationMapIDs;
  links: StationLinkRow[];
  selection: StationMapSelection;
  history?: StationLinkHistory;
  now: number;
  inventory: StationMember[];
  siteLabel: (site: string) => string;
  expanded: boolean;
  zh: boolean;
  onExpand: (expanded: boolean) => void;
}) {
  const { link, site } = selection;
  return (
    <div className="station-link-analysis">
      {!site && (
        <StationLinkTrends
          links={links}
          selected={link?.edge.id}
          history={history}
          now={now}
          zh={zh}
          onSelect={selection.showLink}
        >
          {link && (
            <StationLinkDistribution
              id={ids.distribution}
              link={link}
              inventory={inventory}
              labelSite={siteLabel}
              zh={zh}
            />
          )}
        </StationLinkTrends>
      )}
      <StationLinkStatsTable
        headingID={ids.linkStats}
        links={links}
        selectedLinkID={link?.edge.id}
        zh={zh}
        expanded={expanded}
        onToggleExpand={() => onExpand(!expanded)}
        onSelectLink={selection.inspectLink}
      />
    </div>
  );
}
