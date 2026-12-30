import { Fragment, type ComponentProps, type ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import { RefreshOverlay } from "../../components/shared";
import type { ClusterSummary, CRDNode } from "../../types";
import { isControlPlaneLabels } from "../lib/nodeRole";
import type { StationItem } from "../api";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { bilingual } from "../i18n";
import { outstandingRestart } from "../lib/nodeRestart";
import { vendorHolds } from "../lib/robotHolder";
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

// A place no robot of this page stands at: nobody's, that of a robot on another page, or unreported when vendor robots exist.
function EmptyPlace({
  place,
  robot,
  vendorCount,
  onShowVendor,
  zh,
}: {
  place: string;
  robot?: string;
  vendorCount?: number;
  onShowVendor?: () => void;
  zh: boolean;
}) {
  const t = bilingual(zh);
  if (robot) {
    return (
      <div className="station-empty-place">
        <strong>{place}</strong>
        <small>{t(`${robot} 在另一页`, `${robot} is on another page`)}</small>
      </div>
    );
  }
  if (vendorCount && vendorCount > 0) {
    return (
      <div className="station-empty-place is-vendor-suspect">
        <strong>{place}</strong>
        <small>{t("未上报工位", "Unreported bay")}</small>
        <span className="station-empty-hint">{t("可能已归还厂商", "May be with vendor")}</span>
        {onShowVendor && (
          <button type="button" className="station-empty-action" onClick={onShowVendor}>
            {t(`查看厂商托管 (${vendorCount})`, `View vendor (${vendorCount})`)}
          </button>
        )}
      </div>
    );
  }
  return (
    <div className="station-empty-place">
      <strong>{place}</strong>
      <small>{t("空位", "Empty")}</small>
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
  onShowVendor,
  stationOf,
}: {
  heading: Omit<ComponentProps<typeof StationGroup>, "children">;
  // The cluster's stations; the current card page holds some of them.
  items: FleetStation[];
  fleet: Pick<StationFleet, "cardKeys" | "labelsOf" | "isRobotPlace" | "layByPlace">;
  card: Pick<ComponentProps<typeof StationCardItem>, "actions" | "liveEnabled" | "covered">;
  admissionsRead: boolean;
  onShowVendor?: () => void;
  stationOf: StationOf;
}) {
  const { isRobotPlace } = fleet;
  const t = bilingual(heading.zh);
  const pageItems = items.filter((item) => fleet.cardKeys.has(keyOf(item)));
  if (!pageItems.length && !heading.collapsed) return null;

  const isControlPlane = (item: StationItem) => isControlPlaneLabels(fleet.labelsOf(item));
  const controls = pageItems.filter(isControlPlane);
  const workers = pageItems.filter((item) => !isControlPlane(item));
  const robots = workers.filter(isRobotPlace);
  const others = workers.filter((item) => !isRobotPlace(item));
  const placeOf = (item: FleetStation) => robotPlace(fleet.labelsOf(item));
  const allRobots = items.filter(isRobotPlace);
  const unplacedVendorAll = allRobots.filter((item) => !placeOf(item) && vendorHolds(fleet.labelsOf(item)));
  const places = fleet.layByPlace ? placeCells(robots, allRobots, placeOf) : undefined;
  const unplacedVendor = places ? places.rest.filter((item) => vendorHolds(fleet.labelsOf(item))) : [];
  const unplacedOther = places ? places.rest.filter((item) => !vendorHolds(fleet.labelsOf(item))) : [];
  const robotCard = (item: FleetStation) => <StationCardItem {...card} station={stationOf(item)} variant="robot" />;
  return (
    <StationGroup {...heading}>
      {controls.map((item) => (
        <StationCardItem key={keyOf(item)} {...card} station={stationOf(item)} variant="control" />
      ))}
      {places && unplacedVendorAll.length > 0 && (
        <div className="stations-vendor-banner" role="status">
          <div className="stations-vendor-banner-copy">
            <strong>
              {t(
                `${unplacedVendorAll.length} 台机器人已归还厂商（未上报工位）`,
                `${unplacedVendorAll.length} robots held by vendor (no bay reported)`,
              )}
            </strong>
            <span>
              {t(
                "归还厂商后停止上报工位号，对应空出的工位暂显示为待识别，可随时接管拉回 AstriGuard。",
                "Returned robots stop reporting bay tags; unreported bays may belong to them and can be taken back anytime.",
              )}
            </span>
          </div>
          {onShowVendor && (
            <button type="button" className="secondary-button stations-vendor-banner-btn" onClick={onShowVendor}>
              {t(`查看并拉回 (${unplacedVendorAll.length})`, `View & take back (${unplacedVendorAll.length})`)}
            </button>
          )}
        </div>
      )}
      {robots.length > 0 && places && (
        <>
          <CardGrid items={[]} className="is-robot-grid" renderCard={robotCard}>
            {places.cells.map(({ place, item, elsewhere }) =>
              item ? (
                <Fragment key={place}>{robotCard(item)}</Fragment>
              ) : (
                <EmptyPlace
                  key={place}
                  place={place}
                  robot={elsewhere?.metadata.name}
                  vendorCount={unplacedVendorAll.length}
                  onShowVendor={onShowVendor}
                  zh={heading.zh}
                />
              ),
            )}
          </CardGrid>
          {unplacedVendor.length > 0 && (
            <div className="stations-unplaced-section is-vendor">
              <div className="stations-unplaced-heading">
                <strong>
                  {t(
                    `已归还厂商 · 可拉回 AstriGuard (${unplacedVendor.length})`,
                    `Held by vendor · Ready to take back (${unplacedVendor.length})`,
                  )}
                </strong>
              </div>
              <CardGrid items={unplacedVendor} className="is-robot-grid" renderCard={robotCard} />
            </div>
          )}
          {unplacedOther.length > 0 && (
            <div className="stations-unplaced-section">
              <div className="stations-unplaced-heading">
                <strong>
                  {t(
                    `未上报工位 · 其他机器人 (${unplacedOther.length})`,
                    `No bay reported · Other robots (${unplacedOther.length})`,
                  )}
                </strong>
              </div>
              <CardGrid items={unplacedOther} className="is-robot-grid" renderCard={robotCard} />
            </div>
          )}
        </>
      )}
      {robots.length > 0 && !places && (
        <CardGrid items={robots} className="is-robot-grid" renderCard={robotCard} />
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
