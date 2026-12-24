import { ChevronDown } from "lucide-react";
import { RefreshOverlay } from "../../components/shared";
import { isControlPlaneLabels } from "../lib/nodeRole";
import type { StationItem } from "../api";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { bilingual } from "../i18n";
import { outstandingRestart } from "../lib/nodeRestart";
import { stationCameraCells } from "../lib/stationFleet";
import { CameraWallView } from "./CameraWallView";
import { StationCardItem, StationInventoryRow } from "./StationListParts";
import { AdmissionRecords } from "./AdmissionRecords";
import { CardGrid, StationGroup } from "./StationsSharedView";
import { StationsTableView } from "./StationsTableView";
import type { FleetGroup } from "../lib/stationFleetView";
import { keyOf, selectionKey } from "../lib/stationKeys";
import type { OpenJoin, StationsPageModel } from "./useStationsPage";

function StationsTable({ page }: { page: StationsPageModel }) {
  const { actions, data, fleet, selection, zh } = page;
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
    const { holder } = page.stationOf(item);
    return holder && <RobotHolderSwitch {...holder} zh={zh} />;
  };
  // The first camera with a picture, or the first one there is.
  const previewCamera = (item: StationItem, trigger: HTMLElement) => {
    const cells = stationCameraCells(item, zh);
    const cell =
      cells.find(({ frames, present }) => frames && present !== false) ??
      cells.find(({ present }) => present !== false) ??
      cells[0];
    if (cell) page.stationOf(item).onZoom(cell.view, trigger);
  };
  return (
    <StationsTableView
      items={fleet.unfolded}
      metaByKey={fleet.metaByKey}
      nodesByKey={data.nodesByKey}
      chosen={chosen}
      holder={holderSwitch}
      now={data.now}
      zh={zh}
      restartBusy={restartBusy}
      recheckKey={actions.recheckKey}
      onChoose={selection.choose}
      onPower={actions.powerPress}
      onDetails={page.overlayState.toggleOpen}
      onRecheck={(item) => void actions.recheck(item)}
      onRejoin={(item) => actions.submitRobotRejoin(item, keyOf(item))}
      onPreview={previewCamera}
    />
  );
}

// One cluster's part of the current card page: control plane, robots, then the other nodes as rows.
function StationCardGroup({ page, group }: { page: StationsPageModel; group: FleetGroup }) {
  const { actions, admissions, fleet, overlayState, viewState, stationOf } = page;
  const { isRobotPlace } = fleet;
  const card = { actions, liveEnabled: viewState.cardLive, fps: viewState.fps };
  const admissionsRead = overlayState.showAdmissions && !admissions.admissionsLoading;
  const pageItems = group.items.filter((item) => fleet.cardKeys.has(keyOf(item)));
  if (!pageItems.length && !viewState.collapsed.has(group.id)) return null;

  const isControlPlane = (item: StationItem) => isControlPlaneLabels(fleet.labelsOf(item));
  const controls = pageItems.filter(isControlPlane);
  const workers = pageItems.filter((item) => !isControlPlane(item));
  const robots = workers.filter(isRobotPlace);
  const others = workers.filter((item) => !isRobotPlace(item));
  return (
    <StationGroup {...page.groupToggle(group)}>
      {controls.map((item) => (
        <StationCardItem key={keyOf(item)} {...card} station={stationOf(item)} variant="control" />
      ))}
      {robots.length > 0 && (
        <CardGrid
          items={robots}
          className="is-robot-grid"
          renderCard={(item) => <StationCardItem {...card} station={stationOf(item)} variant="robot" />}
        />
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

function StationsBody({ page }: { page: StationsPageModel }) {
  const { data, fleet, view, viewState, zh } = page;
  const { fps } = viewState;
  const t = bilingual(zh);
  if (data.loading && data.items.length === 0) {
    return <div className="stations-state muted">{t("正在加载…", "Loading…")}</div>;
  }
  if (view === "wall") {
    return (
      <CameraWallView
        items={fleet.wallItems}
        metaByKey={fleet.metaByKey}
        zh={zh}
        fps={fps}
        page={fleet.currentWallPage}
        onPreview={(item, camera, trigger) => page.stationOf(item).onZoom(camera, trigger)}
      />
    );
  }
  if (fleet.visible.length === 0) {
    return (
      <div className="stations-state muted">{t("没有匹配的场站节点", "No matching site nodes")}</div>
    );
  }
  if (view === "table") return <StationsTable page={page} />;
  return [...fleet.groups.values()].map((group) => (
    <StationCardGroup key={group.id} page={page} group={group} />
  ));
}

export function StationsBodyContent({ page }: { page: StationsPageModel }) {
  const { refreshing } = page.data;
  const t = bilingual(page.zh);
  return (
    <section
      className={`stations-groups refreshable-region${refreshing ? " is-refreshing" : ""}`}
      aria-busy={refreshing}
      aria-label={t("场站节点", "Site nodes")}
    >
      <StationsBody page={page} />
      <RefreshOverlay visible={refreshing} label={t("刷新中", "Refreshing")} />
    </section>
  );
}

export function StationsAdmissionsSection({
  page,
  onJoin,
}: {
  page: StationsPageModel;
  onJoin: OpenJoin;
}) {
  const { admissions, data, filters, overlayState, zh } = page;
  const { showAdmissions } = overlayState;
  const t = bilingual(zh);
  const records = admissions.admissions.filter(
    (entry) => !filters.clusterID || entry.cluster_id === filters.clusterID,
  );
  return (
    <section className="stations-admission-section" aria-labelledby="stations-admissions-title">
      <header className="stations-admission-section-heading">
        <button
          type="button"
          id="stations-admissions-title"
          className="stations-group-toggle"
          aria-expanded={showAdmissions}
          onClick={() => overlayState.setShowAdmissions(!showAdmissions)}
        >
          <ChevronDown size={14} aria-hidden="true" />
          <strong>{t("入网记录", "Admission records")}</strong>
        </button>
        {showAdmissions && (
          <span className="stations-table-count">
            {records.length} {t("条记录", "records")}
          </span>
        )}
      </header>
      {showAdmissions &&
        (admissions.admissionsLoading ? (
          <div className="stations-state muted">
            {t("正在加载入网记录…", "Loading admission records…")}
          </div>
        ) : (
          <AdmissionRecords
            admissions={records}
            clusters={data.clusters}
            loadError={admissions.admissionError}
            zh={zh}
            onJoin={onJoin}
            onChanged={() => data.load()}
          />
        ))}
    </section>
  );
}
