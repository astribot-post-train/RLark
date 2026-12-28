import { Fragment, type ComponentProps, type ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import { RefreshOverlay } from "../../components/shared";
import type { ClusterSummary, CRDNode } from "../../types";
import { isControlPlaneLabels } from "../lib/nodeRole";
import type { StationItem } from "../api";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { bilingual } from "../i18n";
import { outstandingRestart } from "../lib/nodeRestart";
import { placeCells, robotPlace } from "../lib/robotPlace";
import { stationCameraCells } from "../lib/stationCameras";
import type { FleetStation } from "../lib/stationFleet";
import { StationCardItem, StationInventoryRow } from "./StationListParts";
import { AdmissionRecords } from "./AdmissionRecords";
import { CardGrid, StationGroup } from "./StationsSharedView";
import { StationsTableView } from "./StationsTableView";
import { keyOf, selectionKey } from "../lib/stationKeys";
import type { StationView } from "./stationView";
import type { useStationAdmissions } from "./useStationAdmissions";
import type { StationFleet } from "./useStationFleet";
import type { OpenJoin, StationActions } from "./useStationsPage";
import type { StationSelection } from "./useStationsViewState";

type StationOf = (item: StationItem) => StationView;

// The first camera with a picture, or the first one there is.
function previewCell(item: FleetStation, zh: boolean) {
  const cells = stationCameraCells(item, zh);
  return (
    cells.find(({ frames, present }) => frames && present !== false) ??
    cells.find(({ present }) => present !== false) ??
    cells[0]
  );
}

export function StationsTable({
  fleet,
  nodesByKey,
  now,
  selection,
  actions,
  stationOf,
  zh,
}: {
  fleet: StationFleet;
  nodesByKey: Record<string, CRDNode>;
  now: number;
  selection: StationSelection;
  actions: StationActions;
  stationOf: StationOf;
  zh: boolean;
}) {
  const { restart } = actions;
  const chosen = new Set(
    fleet.visible
      .filter((item) => fleet.isRobotItem(item) || fleet.isHolderItem(item))
      .filter((item) => selection.chosen.has(selectionKey(item)))
      .map(keyOf),
  );
  const restartBusy = (item: StationItem) =>
    Boolean(outstandingRestart(fleet.restartObservationOf(item))) ||
    (restart.pending && restart.activeLabel === item.metadata.name);
  const holderSwitch = (item: StationItem) => {
    const { holder } = stationOf(item);
    return holder && <RobotHolderSwitch {...holder} zh={zh} />;
  };
  return (
    <StationsTableView
      items={fleet.unfolded}
      metaByKey={fleet.metaByKey}
      nodesByKey={nodesByKey}
      chosen={chosen}
      holder={holderSwitch}
      now={now}
      zh={zh}
      restartBusy={restartBusy}
      recheckKey={actions.recheckKey}
      onChoose={selection.choose}
      onPower={actions.powerPress}
      onDetails={(item) => stationOf(item).onToggle()}
      onRecheck={(item) => void actions.recheck(item)}
      onRejoin={(item) => actions.submitRobotRejoin(item, keyOf(item))}
      onPreview={(item, trigger) => {
        const cell = previewCell(item, zh);
        if (cell) stationOf(item).onZoom(cell.view, trigger);
      }}
    />
  );
}

// A place no robot of this page stands at: nobody's, or that of a robot on another page.
function EmptyPlace({ place, robot, zh }: { place: string; robot?: string; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <div className="station-empty-place">
      <strong>{place}</strong>
      <small>{robot ? t(`${robot} 在另一页`, `${robot} is on another page`) : t("空位", "Empty")}</small>
    </div>
  );
}

// One cluster's part of the current card page: control plane, robots, then the other nodes as rows.
export function StationCardGroup({
  heading,
  items,
  fleet,
  card,
  admissionsRead,
  stationOf,
}: {
  heading: Omit<ComponentProps<typeof StationGroup>, "children">;
  // The cluster's stations; the current card page holds some of them.
  items: FleetStation[];
  fleet: Pick<StationFleet, "cardKeys" | "labelsOf" | "isRobotPlace" | "layByPlace">;
  card: Pick<ComponentProps<typeof StationCardItem>, "actions" | "liveEnabled" | "covered">;
  admissionsRead: boolean;
  stationOf: StationOf;
}) {
  const { isRobotPlace } = fleet;
  const pageItems = items.filter((item) => fleet.cardKeys.has(keyOf(item)));
  if (!pageItems.length && !heading.collapsed) return null;

  const isControlPlane = (item: StationItem) => isControlPlaneLabels(fleet.labelsOf(item));
  const controls = pageItems.filter(isControlPlane);
  const workers = pageItems.filter((item) => !isControlPlane(item));
  const robots = workers.filter(isRobotPlace);
  const others = workers.filter((item) => !isRobotPlace(item));
  const placeOf = (item: FleetStation) => robotPlace(fleet.labelsOf(item));
  const places = fleet.layByPlace ? placeCells(robots, items.filter(isRobotPlace), placeOf) : undefined;
  const robotCard = (item: FleetStation) => <StationCardItem {...card} station={stationOf(item)} variant="robot" />;
  return (
    <StationGroup {...heading}>
      {controls.map((item) => (
        <StationCardItem key={keyOf(item)} {...card} station={stationOf(item)} variant="control" />
      ))}
      {robots.length > 0 && (
        <CardGrid
          items={places ? places.rest : robots}
          className="is-robot-grid"
          renderCard={robotCard}
        >
          {places?.cells.map(({ place, item, elsewhere }) =>
            item ? <Fragment key={place}>{robotCard(item)}</Fragment> : (
              <EmptyPlace key={place} place={place} robot={elsewhere?.metadata.name} zh={heading.zh} />
            ),
          )}
        </CardGrid>
      )}
      {others.length > 0 && (
        <div className="stations-inv-list">
          {others.map((item) => (
            <StationInventoryRow key={keyOf(item)} station={stationOf(item)} admissionsRead={admissionsRead} />
          ))}
        </div>
      )}
    </StationGroup>
  );
}

// The place of the table, the cards or the wall, which stays on screen while a refresh the operator asked for runs.
export function StationsBodyFrame({
  refreshing,
  zh,
  children,
}: {
  refreshing: boolean;
  zh: boolean;
  children: ReactNode;
}) {
  const t = bilingual(zh);
  return (
    <section
      className={`stations-groups refreshable-region${refreshing ? " is-refreshing" : ""}`}
      aria-busy={refreshing}
      aria-label={t("场站节点", "Site nodes")}
    >
      {children}
      <RefreshOverlay visible={refreshing} label={t("刷新中", "Refreshing")} />
    </section>
  );
}

export function StationsAdmissionsSection({
  open,
  admissions,
  clusters,
  clusterID,
  zh,
  onOpen,
  onJoin,
  onChanged,
}: {
  open: boolean;
  admissions: ReturnType<typeof useStationAdmissions>;
  clusters: ClusterSummary[];
  // The cluster the page is filtered by; empty for every one.
  clusterID: string;
  zh: boolean;
  onOpen: (open: boolean) => void;
  onJoin: OpenJoin;
  onChanged: () => Promise<void>;
}) {
  const t = bilingual(zh);
  const records = admissions.admissions.filter((entry) => !clusterID || entry.cluster_id === clusterID);
  return (
    <section className="stations-admission-section" aria-labelledby="stations-admissions-title">
      <header className="stations-admission-section-heading">
        <button
          type="button"
          id="stations-admissions-title"
          className="stations-group-toggle"
          aria-expanded={open}
          onClick={() => onOpen(!open)}
        >
          <ChevronDown size={14} aria-hidden="true" />
          <strong>{t("入网记录", "Admission records")}</strong>
        </button>
        {open && (
          <span className="stations-table-count">
            {records.length} {t("条记录", "records")}
          </span>
        )}
      </header>
      {open &&
        (admissions.admissionsLoading ? (
          <div className="stations-state muted">
            {t("正在加载入网记录…", "Loading admission records…")}
          </div>
        ) : (
          <AdmissionRecords
            admissions={records}
            clusters={clusters}
            loadError={admissions.admissionError}
            zh={zh}
            onJoin={onJoin}
            onChanged={onChanged}
          />
        ))}
    </section>
  );
}
