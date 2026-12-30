import "../components/nodeNetwork.css";
import { useEffect, useState } from "react";
import { Boxes, CheckSquare, KeyRound, ListFilter } from "lucide-react";
import type { Copy } from "../../i18n";
import { stationsApi } from "../api";
import { ConfirmDialog } from "../components/ConfirmDialog";
import { FleetPagination } from "../components/FleetPagination";
import { bilingual } from "../i18n";
import { nodeLabel } from "../lib/displayName";
import { robotHolderConfirm, robotHolderRefusal, type RobotHolder } from "../lib/robotHolder";
import type { FleetPowerFilter, FleetViewMode, SummaryFilter } from "../lib/stationFleetFilters";
import { buildStationKpis } from "../lib/stationKpis";
import { keyOf, selectionKey } from "../lib/stationKeys";
import { stationsOfPhase } from "../lib/stationRecord";
import { CameraWallView } from "./CameraWallView";
import { NodeOperations } from "./NodeOperations";
import {
  StationCardGroup,
  StationsAdmissionsSection,
  StationsBodyFrame,
  StationsTable,
} from "./StationsBodyParts";
import type { StationsFilterControl } from "./StationsFleetFilters";
import { StationOverlays } from "./StationOverlays";
import { StationsSelectionBar } from "./StationsSelectionBar";
import { StationsSharedView, type StationsToolbarControl } from "./StationsSharedView";
import type { StationsPhaseControl, StationsPhaseTab, StationsViewControl } from "./StationsTabsRow";
import { useStationsPage, type OpenJoin, type StationsPageModel } from "./useStationsPage";
import "./Stations.css";
import "./StationsSelection.css";
import "./StationRecords.css";
import "./StationsCards.css";
import "../components/controlPlaneBadge.css";

const VALID_SUMMARY_FILTERS = new Set<string>([
  "robots", "allClear", "alerts", "vendor", "driver", "powered", "off",
  "home", "notHome", "calling", "camera", "occupied", "free", "offline",
]);
const VALID_POWER_FILTERS = new Set<string>(["all", "running", "powered", "off", "alert"]);

// Sync deep-link query params from Overview chips / statusPill (e.g. ?alertOnly=1, ?summary=vendor, ?phase=Offline).
function useUrlFilterSync(filters: StationsPageModel["filters"]) {
  useEffect(() => {
    const apply = () => {
      const params = new URLSearchParams(window.location.search);
      const phase = params.get("phase");
      const summary = params.get("summary");
      const alertOnly = params.get("alertOnly");
      const q = params.get("q");
      const cluster = params.get("cluster");
      const power = params.get("power");
      if (phase !== null) filters.setPhase(phase);
      if (summary !== null && VALID_SUMMARY_FILTERS.has(summary)) {
        filters.setSummaryFilter(summary as SummaryFilter);
      }
      if (alertOnly === "1" || alertOnly === "true") {
        filters.setAlertOnly(true);
      }
      if (q !== null) filters.setSearch(q);
      if (cluster !== null) filters.setClusterID(cluster);
      if (power !== null && VALID_POWER_FILTERS.has(power)) {
        filters.setPowerFilter(power as FleetPowerFilter);
      }
    };
    apply();
    window.addEventListener("popstate", apply);
    return () => window.removeEventListener("popstate", apply);
    // Run on mount and browser history navigation only so user edits aren't overwritten.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
}

function phaseControl({ data, filters, fleet, zh }: StationsPageModel): StationsPhaseControl {
  const t = bilingual(zh);
  const { metrics } = fleet;
  const selectPhase = (value: string) => {
    filters.setPhase(value);
    filters.setSummaryFilter("");
    filters.setAlertOnly(false);
  };
  const selectSummary = (summary: SummaryFilter) => {
    const next = filters.summaryFilter === summary ? "" : summary;
    filters.setPhase("");
    filters.setAlertOnly(false);
    filters.setSummaryFilter(next);
  };
  const retiredCount = stationsOfPhase(data.items, "Retired").length;
  const vendorCount = [...fleet.metaByKey.values()].filter((meta) => meta.vendorHeld).length;
  const hasSummary = Boolean(filters.summaryFilter) || filters.alertOnly;
  const tabs: StationsPhaseTab[] = [
    {
      value: "",
      label: t("全部", "All"),
      count: data.items.length,
      active: !filters.phase && !hasSummary,
      onSelect: () => selectPhase(""),
    },
    {
      value: "Bound",
      label: t("在线", "Online"),
      count: stationsOfPhase(data.items, "Bound").length,
      active: filters.phase === "Bound" && !hasSummary,
      onSelect: () => selectPhase("Bound"),
    },
    {
      value: "summary:occupied",
      label: t("Run 占用", "In use"),
      count: metrics.occupied,
      active: filters.summaryFilter === "occupied",
      onSelect: () => selectSummary("occupied"),
    },
    {
      value: "summary:alerts",
      label: t("需关注", "Attention"),
      count: metrics.alerts,
      active: filters.summaryFilter === "alerts" || filters.alertOnly,
      onSelect: () => selectSummary("alerts"),
    },
    {
      value: "summary:vendor",
      label: t("厂商托管", "Vendor"),
      count: vendorCount,
      active: filters.summaryFilter === "vendor",
      onSelect: () => selectSummary("vendor"),
    },
    {
      value: "Offline",
      label: t("离线", "Offline"),
      count: stationsOfPhase(data.items, "Offline").length,
      active: filters.phase === "Offline" && !hasSummary,
      onSelect: () => selectPhase("Offline"),
    },
    {
      value: "Conflict",
      label: t("冲突", "Conflicts"),
      count: stationsOfPhase(data.items, "Conflict").length,
      active: filters.phase === "Conflict" && !hasSummary,
      onSelect: () => selectPhase("Conflict"),
    },
  ];
  if (retiredCount > 0 || filters.phase === "Retired") {
    tabs.push({
      value: "Retired",
      label: t("已移除", "Retired"),
      count: retiredCount,
      active: filters.phase === "Retired" && !hasSummary,
      onSelect: () => selectPhase("Retired"),
    });
  }
  return {
    value: filters.phase,
    tabs,
    count: (value) => stationsOfPhase(data.items, value).length,
    onChange: selectPhase,
  };
}

function viewControl({ fleet, view, viewState, zh }: StationsPageModel): StationsViewControl {
  const t = bilingual(zh);
  const modes: [FleetViewMode, string][] = [
    ["cards", t("卡片", "Cards")],
    ["wall", t("监控墙", "Camera wall")],
    ["table", t("列表", "List")],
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
    },
    cardPage: fleet.currentCardPage,
    cardPages: fleet.cardPages,
    onCardPage: viewState.setCardPage,
  };
}

function PrimaryActions({
  page,
  holderPending,
  pickedCount,
  onJoin,
  onHolderBatch,
}: {
  page: StationsPageModel;
  holderPending: boolean;
  pickedCount: number;
  onJoin: OpenJoin;
  onHolderBatch: (holder: RobotHolder) => void;
}) {
  const { data, zh } = page;
  const t = bilingual(zh);
  const nonePicked = pickedCount === 0;
  const disabledTitle = nonePicked ? t("先勾选机器人", "Choose robots first") : undefined;
  return (
    <>
      <button
        type="button"
        className="secondary-button stations-holder-btn"
        disabled={holderPending || nonePicked}
        title={disabledTitle}
        onClick={() => onHolderBatch("vendor")}
      >
        {t("归还厂商", "Return to vendor")}
      </button>
      <button
        type="button"
        className="primary-button stations-holder-btn"
        disabled={holderPending || nonePicked}
        title={disabledTitle}
        onClick={() => onHolderBatch("rlark")}
      >
        {t("AstriGuard 接管", "AstriGuard takeover")}
      </button>
      <button
        type="button"
        className="secondary-button station-join-code"
        onClick={() => onJoin()}
        disabled={!data.clusters.length}
      >
        <KeyRound size={15} aria-hidden="true" />
        {t("加入节点", "Add node")}
      </button>
    </>
  );
}

function FilterExtras({
  page,
  batchMode,
  onToggleBatch,
  onModels,
}: {
  page: StationsPageModel;
  batchMode: boolean;
  onToggleBatch: () => void;
  onModels: () => void;
}) {
  const { filters, overlayState, zh } = page;
  const t = bilingual(zh);
  return (
    <>
      <button
        type="button"
        className="secondary-button"
        aria-pressed={batchMode}
        onClick={onToggleBatch}
      >
        <CheckSquare size={14} aria-hidden="true" />
        {t("批量操作栏", "Batch bar")}
      </button>
      <button
        type="button"
        className="secondary-button station-operation-history"
        onClick={() => overlayState.setShowNodeOperations((value) => !value)}
        disabled={!filters.clusterID}
        aria-expanded={overlayState.showNodeOperations}
      >
        <ListFilter size={14} aria-hidden="true" />
        {t("节点操作", "Node operations")}
      </button>
      <button type="button" className="secondary-button" onClick={onModels}>
        <Boxes size={14} aria-hidden="true" />
        {t("机器人型号", "Robot models")}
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

function selectionBar(
  { actions, fleet, groupToggle, selection, stationOf, toggles, view, viewState, zh }: StationsPageModel,
  batchMode: boolean,
  onCloseBatch: () => void,
) {
  // Each group of cards has its cluster's heading over it; the table has none, so the bar takes them.
  const headed = view === "table" ? [...fleet.groups.values()] : [];
  const showControls = selection.chosen.size > 0 || batchMode;
  if (!showControls && headed.length === 0) return false;
  return (
    <StationsSelectionBar
      fleet={fleet}
      selection={selection}
      toggles={toggles}
      power={actions.power}
      showControls={showControls}
      onCloseBatch={batchMode ? onCloseBatch : undefined}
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
        covered={page.covered}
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
  const card = { actions, liveEnabled: viewState.cardLive, covered: page.covered };
  return [...fleet.groups.values()].map((group) => (
    <StationCardGroup
      key={group.id}
      heading={page.groupToggle(group)}
      items={group.items}
      fleet={fleet}
      card={card}
      admissionsRead={overlayState.showAdmissions && !admissions.admissionsLoading}
      onShowVendor={() => {
        page.filters.setPhase("");
        page.filters.setAlertOnly(false);
        page.filters.setSummaryFilter("vendor");
      }}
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
  const { data, filters, fleet, overlayState, selection, toggles, view, zh } = page;
  useUrlFilterSync(filters);
  const t = bilingual(zh);
  const [batchMode, setBatchMode] = useState(false);
  const [holderAsking, setHolderAsking] = useState<RobotHolder>();
  const [holderPending, setHolderPending] = useState(false);
  const [holderError, setHolderError] = useState("");

  const pickedHolders = fleet.holderItems
    .filter((item) => selection.chosen.has(selectionKey(item)))
    .map((item) => page.stationOf(item).holder!.node);

  const onHolderBatch = (holder: RobotHolder) => {
    setHolderError("");
    if (pickedHolders.length === 0) {
      setBatchMode(true);
      return;
    }
    setHolderAsking(holder);
  };

  const confirmHolderBatch = async (holder: RobotHolder) => {
    setHolderAsking(undefined);
    setHolderPending(true);
    setHolderError("");
    const results = await Promise.allSettled(
      pickedHolders.map((node) => stationsApi.setRobotHolder(node.metadata.name, node.metadata.namespace!, holder, false)),
    );
    const failed = results
      .flatMap((result, i) =>
        result.status === "rejected"
          ? [`${nodeLabel(pickedHolders[i])}: ${robotHolderRefusal(result.reason as Error, zh)}`]
          : [])
      .join(t("；", "; "));
    if (failed) setHolderError(failed);
    setHolderPending(false);
  };

  const overlays = (
    <>
      <StationOverlays
        detail={page.detail}
        actions={page.actions}
        overlays={overlayState}
        heldRobots={fleet.heldRobots}
        readError={data.error}
        zh={zh}
        onRefresh={() => void data.load()}
      />
      {holderAsking && (
        <ConfirmDialog
          text={robotHolderConfirm(pickedHolders.map(nodeLabel), holderAsking, zh)}
          zh={zh}
          yes={holderAsking === "rlark" ? t("接管", "Take over") : t("归还", "Return")}
          onAnswer={(yes) => (yes ? void confirmHolderBatch(holderAsking) : setHolderAsking(undefined))}
        />
      )}
    </>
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
        primaryActions: (
          <PrimaryActions
            page={page}
            holderPending={holderPending}
            pickedCount={pickedHolders.length}
            onJoin={onJoin}
            onHolderBatch={onHolderBatch}
          />
        ),
        filterExtras: (
          <FilterExtras
            page={page}
            batchMode={batchMode}
            onToggleBatch={() => setBatchMode((value) => !value)}
            onModels={onModels}
          />
        ),
        below: overlayState.showNodeOperations && filters.clusterID && (
          <NodeOperations
            key={filters.clusterID}
            clusterID={filters.clusterID}
            zh={zh}
            nodeAt={data.nodeAt}
          />
        ),
      }}
      error={[holderError, toggles.error, data.error].filter(Boolean).join(t("；", "; "))}
      filters={filterControl(page)}
      selection={view !== "wall" && selectionBar(page, batchMode, () => setBatchMode(false))}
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
