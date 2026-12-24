import "../components/nodeNetwork.css";
import { Boxes, KeyRound, ListFilter } from "lucide-react";
import type { Copy } from "../../i18n";
import { bilingual } from "../i18n";
import { stationsOfPhase } from "../lib/stationRecord";
import type { FleetViewMode } from "../lib/stationFleetFilters";
import { FleetPagination } from "../components/FleetPagination";
import { CameraWallView } from "./CameraWallView";
import { StationOverlays } from "./StationOverlays";
import { NodeOperations } from "./NodeOperations";
import {
  StationCardGroup,
  StationsAdmissionsSection,
  StationsBodyFrame,
  StationsTable,
} from "./StationsBodyParts";
import { StationsSelectionBar } from "./StationsSelectionBar";
import type { StationsFilterControl } from "./StationsFleetFilters";
import { StationsSharedView, type StationsToolbarControl } from "./StationsSharedView";
import type { StationsPhaseControl, StationsViewControl } from "./StationsTabsRow";
import { buildStationKpis } from "../lib/stationKpis";
import { useStationsPage, type OpenJoin, type StationsPageModel } from "./useStationsPage";
import "./Stations.css";
import "./StationsSelection.css";
import "./StationRecords.css";
import "./StationsCards.css";
import "../components/controlPlaneBadge.css";

function phaseControl({ data, filters, zh }: StationsPageModel): StationsPhaseControl {
  const t = bilingual(zh);
  return {
    value: filters.phase,
    tabs: [
      { value: "", label: t("全部", "All") },
      { value: "Bound", label: t("在线", "Online") },
      { value: "Offline", label: t("离线", "Offline") },
      { value: "Conflict", label: t("冲突", "Conflicts") },
      { value: "Retired", label: t("已移除", "Retired") },
    ],
    count: (value) => stationsOfPhase(data.items, value).length,
    onChange: filters.setPhase,
  };
}

function viewControl({ fleet, view, viewState, zh }: StationsPageModel): StationsViewControl {
  const t = bilingual(zh);
  const modes: [FleetViewMode, string][] = [
    ["table", t("列表", "List")],
    ["cards", t("卡片", "Cards")],
    ["wall", t("监控墙", "Camera wall")],
  ];
  return {
    mode: view,
    onChange: viewState.changeView,
    modes,
    cardPageSize: viewState.cardPageSize,
    onCardPageSize: (size) => {
      viewState.setCardPageSize(size);
      viewState.setCardPage(1);
    },
    live: {
      cardLive: viewState.cardLive,
      onCardLive: viewState.setCardLive,
      liveStreams: viewState.liveStreams,
      onLiveStreams: viewState.setLiveStreams,
      fps: viewState.fps,
      onFps: viewState.setFps,
    },
    cardPage: fleet.currentCardPage,
    cardPages: fleet.cardPages,
    onCardPage: viewState.setCardPage,
  };
}

function ToolbarButtons({
  page,
  onJoin,
  onModels,
}: {
  page: StationsPageModel;
  onJoin: OpenJoin;
  onModels: () => void;
}) {
  const { data, filters, overlayState } = page;
  const t = bilingual(page.zh);
  return (
    <>
      <button
        type="button"
        className="secondary-button station-operation-history"
        onClick={() => overlayState.setShowNodeOperations((value) => !value)}
        disabled={!filters.clusterID}
        aria-expanded={overlayState.showNodeOperations}
      >
        <ListFilter size={15} />
        {t("节点操作", "Node operations")}
      </button>
      <button type="button" className="secondary-button" onClick={onModels}>
        {t("机器人型号", "Robot models")}
        <Boxes size={14} />
      </button>
      <button
        type="button"
        className="primary-button station-join-code"
        onClick={() => onJoin()}
        disabled={!data.clusters.length}
      >
        <KeyRound size={15} />
        {t("加入节点", "Add node")}
      </button>
    </>
  );
}

function toolbarControl({
  data,
  filters,
  fleet,
  toggles,
}: StationsPageModel): StationsToolbarControl {
  return {
    search: filters.search,
    onSearch: filters.setSearch,
    searchCount: fleet.visible.length,
    onRefresh: async () => {
      if (data.refreshing) return;
      data.setRefreshing(true);
      toggles.setError("");
      await data.load();
    },
    refreshing: data.refreshing,
    clusters: fleet.orderedClusters,
    clusterID: filters.clusterID,
    onCluster: filters.setClusterID,
  };
}

function WallControls({ page }: { page: StationsPageModel }) {
  const { fleet, viewState, zh } = page;
  const t = bilingual(zh);
  const showAllRobots = () => {
    viewState.setWallKeys(new Set());
    viewState.setWallPage(1);
  };
  return (
    <div className="stations-wall-controls">
      {viewState.wallKeys.size > 0 && (
        <button type="button" className="secondary-button" onClick={showAllRobots}>
          {t("显示全部机器人", "Show all robots")}
        </button>
      )}
      <FleetPagination
        page={fleet.currentWallPage}
        pageCount={fleet.wallPages}
        zh={zh}
        onPage={viewState.setWallPage}
      />
    </div>
  );
}

function filterControl(page: StationsPageModel): StationsFilterControl {
  const { filters, fleet, zh } = page;
  return {
    kpis: buildStationKpis(fleet.metaByKey, fleet.robotPlaces, fleet.metrics, fleet.metrics.robots, zh),
    summary: filters.summaryFilter,
    onSummary: (id) => filters.setSummaryFilter(id === filters.summaryFilter ? "" : id),
    alertOnly: filters.alertOnly,
    onAlertOnly: filters.setAlertOnly,
    node: {
      models: fleet.models,
      model: filters.model,
      onModel: filters.setModel,
      zones: fleet.zones,
      zone: filters.zone,
      onZone: filters.setZone,
      occupancy: filters.occupancy,
      onOccupancy: filters.setOccupancy,
    },
    power: filters.powerFilter,
    onPower: filters.setPowerFilter,
    sort: filters.sort,
    onSort: filters.setSort,
    wallControls: page.view === "wall" && <WallControls page={page} />,
  };
}

function selectionBar({
  actions, fleet, groupToggle, selection, stationOf, toggles, view, viewState, zh,
}: StationsPageModel) {
  // Each group of cards has its cluster's heading over it; the table has none, so the bar takes them.
  const headed = view === "table" ? [...fleet.groups.values()] : [];
  return (
    <StationsSelectionBar
      fleet={fleet}
      selection={selection}
      toggles={toggles}
      power={actions.power}
      clusterHeadings={headed.map((group) => ({ id: group.id, ...groupToggle(group) }))}
      stationOf={stationOf}
      zh={zh}
      onAddToWall={(robotKeys) => {
        viewState.setWallKeys((current) => new Set([...current, ...robotKeys]));
        viewState.changeView("wall");
      }}
    />
  );
}

// The site nodes the filters leave, in the view chosen.
function StationsBody({ page }: { page: StationsPageModel }) {
  const { actions, admissions, data, fleet, overlayState, stationOf, view, viewState, zh } = page;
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
        onPreview={(item, camera, trigger) => stationOf(item).onZoom(camera, trigger)}
      />
    );
  }
  if (fleet.visible.length === 0) {
    return (
      <div className="stations-state muted">{t("没有匹配的场站节点", "No matching site nodes")}</div>
    );
  }
  if (view === "table") {
    return (
      <StationsTable
        fleet={fleet}
        nodesByKey={data.nodesByKey}
        now={data.now}
        selection={page.selection}
        actions={actions}
        stationOf={stationOf}
        zh={zh}
      />
    );
  }
  const card = { actions, liveEnabled: viewState.cardLive, fps: viewState.fps };
  return [...fleet.groups.values()].map((group) => (
    <StationCardGroup
      key={group.id}
      heading={page.groupToggle(group)}
      items={group.items}
      fleet={fleet}
      card={card}
      admissionsRead={overlayState.showAdmissions && !admissions.admissionsLoading}
      stationOf={stationOf}
    />
  ));
}

export function StationsPage({
  copy,
  onJoin,
  onModels,
}: {
  copy: Copy;
  onJoin: OpenJoin;
  onModels: () => void;
}) {
  const page = useStationsPage(copy, onJoin);
  const { data, filters, overlayState, toggles, view, zh } = page;
  const t = bilingual(zh);
  const overlays = (
    <StationOverlays
      detail={page.detail}
      actions={page.actions}
      overlays={overlayState}
      heldRobots={page.fleet.heldRobots}
      fps={page.viewState.fps}
      readError={data.error}
      zh={zh}
      onRefresh={() => void data.load()}
    />
  );
  return (
    <StationsSharedView
      overlays={overlays}
      zh={zh}
      copy={copy}
      phase={phaseControl(page)}
      view={viewControl(page)}
      toolbar={{
        ...toolbarControl(page),
        extras: <ToolbarButtons page={page} onJoin={onJoin} onModels={onModels} />,
        below: overlayState.showNodeOperations && filters.clusterID && (
          <NodeOperations
            key={filters.clusterID}
            clusterID={filters.clusterID}
            zh={zh}
            nodeAt={data.nodeAt}
          />
        ),
      }}
      error={[toggles.error, data.error].filter(Boolean).join(t("；", "; "))}
      filters={filterControl(page)}
      selection={view !== "wall" && selectionBar(page)}
    >
      <StationsBodyFrame refreshing={data.refreshing} zh={zh}>
        <StationsBody page={page} />
      </StationsBodyFrame>
      <StationsAdmissionsSection
        open={overlayState.showAdmissions}
        admissions={page.admissions}
        clusters={data.clusters}
        clusterID={filters.clusterID}
        zh={zh}
        onOpen={overlayState.setShowAdmissions}
        onJoin={onJoin}
        onChanged={data.load}
      />
    </StationsSharedView>
  );
}
