import "../components/nodeNetwork.css";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Boxes, KeyRound, ListFilter } from "lucide-react";
import { usePersistentState } from "../../hooks";
import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import type { StationItem } from "../api";
import { useConfirmHost } from "../components/ConfirmDialog";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { useRobotMachines } from "../components/useRobotMachines";
import { bilingual } from "../i18n";
import {
  DEFAULT_CAMERA_FPS,
  cameraCells,
  publishedCameras,
  type CameraCell,
  type CameraFps,
  type CameraView,
} from "../lib/cameras";
import {
  LIVE_STREAM_CHOICES,
  liveStreamLimit,
  type LiveStreamChoice,
} from "../lib/cameraLiveSettings";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import { stationsOfPhase } from "../lib/nodeRemoval";
import { outstandingRestart } from "../lib/nodeRestart";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import {
  defaultViewModeForCount,
  type FleetOccupancyFilter,
  type FleetPowerFilter,
  type FleetSortKey,
  type FleetViewMode,
} from "../lib/stationFleet";
import { webBase } from "../lib/webBase";
import { FleetPagination } from "./CameraWallView";
import type { StationCardVariant } from "./StationCard";
import {
  StationCardItem,
  StationInventoryRow,
  type FleetGroup,
  type StationCardActions,
} from "./StationListParts";
import { NodeOperations } from "./StationRecords";
import {
  StationOverlays,
  StationsAdmissionsSection,
  StationsBodyContent,
  StationsSelectionBar,
} from "./StationsBodyParts";
import { StationsSharedView, type SummaryFilter } from "./StationsSharedView";
import { useStationActions } from "./useStationActions";
import { useStationFleet } from "./useStationFleet";
import {
  buildStationKpis,
  keyOf,
  selectionKey,
  useRobotFleetToggles,
  useStationAdmissions,
  useStationsData,
} from "./useStationsData";
import "./Stations.css";
import "./StationsCards.css";
import "../components/controlPlaneBadge.css";

const VIEW_STORAGE_KEY = "rlark.stations.view";

function savedViewMode(): FleetViewMode | null {
  try {
    const mode = localStorage.getItem(VIEW_STORAGE_KEY);
    return mode === "table" || mode === "cards" || mode === "wall" ? mode : null;
  } catch {
    return null;
  }
}

export function StationsPage({
  copy: c,
  onJoin,
  onModels,
}: {
  copy: Copy;
  onJoin: (reissued?: IssuedNodeAdmission, sshJoin?: NodeJoinTarget) => void;
  onModels?: () => void;
}) {
  const zh = c.nav.overview === "总览";
  const t = bilingual(zh);
  const publicInventory = webBase() === "/rlark";

  const [clusterID, setClusterID] = useState("");
  const [phase, setPhase] = useState("");
  const [search, setSearch] = useState("");
  const [summaryFilter, setSummaryFilter] = useState<SummaryFilter>("");
  const [alertOnly, setAlertOnly] = useState(false);
  const [model, setModel] = useState("");
  const [zone, setZone] = useState("");
  const [powerFilter, setPowerFilter] = useState<FleetPowerFilter>("all");
  const [occupancy, setOccupancy] = useState<FleetOccupancyFilter>("all");
  const [sort, setSort] = useState<FleetSortKey>("name");
  const [savedView, setSavedView] = useState<FleetViewMode | null>(savedViewMode);
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const [cardPage, setCardPage] = useState(1);
  const [cardPageSize, setCardPageSize] = useState(48);
  const [cardLive, setCardLive] = useState(true);
  const [storedLiveStreams, setLiveStreams] = usePersistentState<LiveStreamChoice>(
    "rlark.stations.liveStreams",
    "all",
  );
  const liveStreams: LiveStreamChoice = (
    LIVE_STREAM_CHOICES as readonly (number | "all")[]
  ).includes(storedLiveStreams)
    ? storedLiveStreams
    : "all";
  const [fps, setFps] = usePersistentState<CameraFps>(
    "rlark.stations.cameraFps",
    DEFAULT_CAMERA_FPS,
  );
  const [wallKeys, setWallKeys] = useState<Set<string>>(new Set());
  const [wallPage, setWallPage] = useState(1);
  const [showAdmissions, setShowAdmissions] = useState(false);
  const [showNodeOperations, setShowNodeOperations] = useState(false);
  const [chosen, setChosen] = useState<Set<string>>(new Set());
  const [openKey, setOpenKey] = useState("");
  const [zoom, setZoom] = useState<{
    item: StationItem;
    view: CameraView;
    cell?: CameraCell;
    trigger: HTMLElement;
  }>();
  const [toastHost, setToastHost] = useState<HTMLElement | null>(null);
  const confirmHost = useConfirmHost();
  const stopHost = confirmHost ?? toastHost;

  const {
    items,
    clusters,
    nodesByKey,
    setNodesByKey,
    serverSummary,
    siteNodes,
    siteDataState,
    loading,
    refreshing,
    setRefreshing,
    error,
    setError,
    now,
    load,
    nodeAt,
    nodeOf,
    siteNodeOf,
  } = useStationsData({ clusterID, publicInventory, zh });

  const detailItem = openKey ? items.find((item) => keyOf(item) === openKey) : undefined;
  const detailsID = detailItem
    ? `station-details-${detailItem.metadata.namespace}-${detailItem.metadata.name}`
    : "";
  const detailClusterID =
    detailItem && clusterForStation(clusters, detailItem.metadata.namespace)?.id;
  const admissionsScope = showAdmissions ? "*" : detailClusterID || "";

  const { admissions, admissionsLoading, admissionError, admissionsByKey } = useStationAdmissions({
    clusters,
    clusterID,
    admissionsScope,
  });

  useEffect(() => {
    if (!openKey && !zoom) {
      setToastHost(null);
      return;
    }
    let raf2 = 0;
    const raf1 = window.requestAnimationFrame(() => {
      raf2 = window.requestAnimationFrame(() => {
        setToastHost(
          document.querySelector(
            ".station-detail-dialog[open] > .station-toast-host, .station-camera-dialog[open] .station-toast-host",
          ),
        );
      });
    });
    return () => {
      window.cancelAnimationFrame(raf1);
      window.cancelAnimationFrame(raf2);
    };
  }, [openKey, zoom]);

  const admissionOf = (item: StationItem) =>
    admissionsByKey.get(
      `${clusterForStation(clusters, item.metadata.namespace)?.id}/${item.metadata.name}`,
    );
  const holderMachines = useRobotMachines(!publicInventory && items.length > 0).machines;

  const {
    places,
    fleetByKey,
    metaByKey,
    labelsOf,
    isRobotItem,
    isRobotPlace,
    isHolderItem,
    restartObservationOf,
    powerNoteOf,
    metrics,
    robotCount,
    visible,
    models,
    zones,
    orderedClusters,
    groups,
    unfolded,
    cardPages,
    currentCardPage,
    cardKeys,
    visibleRobots,
    wallItems,
    wallPages,
    currentWallPage,
    holderItems,
    chosenItems,
    entries,
    heldRobots,
    chosenEntries,
  } = useStationFleet({
    items,
    clusters,
    nodesByKey,
    siteNodes,
    admissionsByKey,
    holderMachines,
    serverSummary,
    publicInventory,
    clusterID,
    phase,
    search,
    summaryFilter,
    alertOnly,
    model,
    zone,
    powerFilter,
    occupancy,
    sort,
    collapsed,
    cardPage,
    cardPageSize,
    wallKeys,
    wallPage,
    chosen,
  });

  const [initialView, setInitialView] = useState<FleetViewMode>();
  const view = savedView ?? initialView ?? defaultViewModeForCount(robotCount, null);
  useEffect(() => {
    if (!loading && siteDataState !== "loading" && !initialView) {
      setInitialView(defaultViewModeForCount(robotCount, null));
    }
  }, [loading, siteDataState, initialView, robotCount]);
  const changeView = (mode: FleetViewMode) => {
    setSavedView(mode);
    try {
      localStorage.setItem(VIEW_STORAGE_KEY, mode);
    } catch {
      /* The current view is still available. */
    }
  };

  const liveLimit = liveStreamLimit(
    liveStreams,
    unfolded.filter((item) => cardKeys.has(keyOf(item)) && isRobotPlace(item)).length,
  );
  useLayoutEffect(() => {
    if (view !== "wall") cameraMediaScheduler.setMaxLiveStreams(liveLimit);
  }, [view, liveLimit]);
  useEffect(() => {
    setCardPage(1);
    setWallPage(1);
  }, [phase, search, model, zone, powerFilter, occupancy, alertOnly, sort, clusterID, summaryFilter]);

  const choose = useCallback((item: StationItem, checked: boolean) => {
    setChosen((current) => {
      const next = new Set(current);
      if (checked) next.add(selectionKey(item));
      else next.delete(selectionKey(item));
      return next;
    });
  }, []);

  const holderNode = (item: StationItem): CRDNode =>
    ({
      ...nodesByKey[keyOf(item)],
      metadata: {
        ...nodesByKey[keyOf(item)]?.metadata,
        name: item.metadata.name,
        namespace: item.metadata.namespace,
        labels: labelsOf(item),
      },
    }) as CRDNode;
  const holderSwitch = (item: StationItem) =>
    isHolderItem(item) ? (
      <RobotHolderSwitch
        node={holderNode(item)}
        machine={holderMachines[item.metadata.name]}
        zh={zh}
      />
    ) : null;

  const {
    muting,
    callsMuted,
    muteCalls,
    poseDesiredPending,
    poseDesiredHome,
    notHome,
    toggleDesiredPose,
  } = useRobotFleetToggles({ heldRobots, chosenEntries, nodesByKey, zh, load, setError });
  const recordAdmissions = clusterID
    ? admissions.filter((entry) => entry.cluster_id === clusterID)
    : admissions;

  const focusExpander = (item: StationItem) =>
    window.requestAnimationFrame(() =>
      document.getElementById(`station-expand-${item.metadata.namespace}-${item.metadata.name}`)?.focus(),
    );
  const closePanel = (item: StationItem) => {
    setOpenKey("");
    focusExpander(item);
  };
  const toggleOpen = (item: StationItem) => {
    const key = keyOf(item);
    if (openKey === key) closePanel(item);
    else setOpenKey(key);
  };
  const openZoom = (item: StationItem, cameraView: CameraView, trigger: HTMLElement) => {
    const cells = cameraCells(
      publishedCameras(
        siteNodeOf(item)?.cameras ?? fleetByKey.get(keyOf(item))?.annotations?.["rlark.io/cameras"],
      ),
      zh,
      publicInventory || siteDataState !== "unavailable",
    );
    setZoom({ item, view: cameraView, cell: cells.find((cell) => cell.view === cameraView), trigger });
  };
  const closeZoom = () => {
    const trigger = zoom?.trigger;
    setZoom(undefined);
    window.requestAnimationFrame(() => trigger?.focus());
  };

  const {
    deletePending,
    admissionPending,
    actionError,
    setActionError,
    recheckKey,
    power,
    restart,
    rejoinNotice,
    rejoinTasks,
    submitRobotRejoin,
    removeRecord,
    actAdmission,
    powerPress,
    recheck,
    manualRobotRejoin,
    restartPress,
  } = useStationActions({
    items,
    clusters,
    nodesByKey,
    setNodesByKey,
    siteDataState,
    publicInventory,
    now,
    zh,
    load,
    setError,
    onJoin,
    isRobotItem,
    siteNodeOf,
    admissionOf,
    labelsOf,
  });

  const cardHandlers = useRef({ powerPress, restartPress, recheck, toggleOpen, openZoom });
  cardHandlers.current = { powerPress, restartPress, recheck, toggleOpen, openZoom };
  const cardActions = useMemo(
    () =>
      new Map(
        places.map((item): [string, StationCardActions] => [
          keyOf(item),
          {
            press: (action, label) => cardHandlers.current.powerPress(item, action, label),
            start: () => void cardHandlers.current.restartPress(item),
            run: () => void cardHandlers.current.recheck(item),
            onToggle: () => cardHandlers.current.toggleOpen(item),
            onChoose: (checked) => choose(item, checked),
            onZoom: (camera, trigger) => cardHandlers.current.openZoom(item, camera, trigger),
          },
        ]),
      ),
    [places, choose],
  );

  const renderCard = (item: StationItem, variant: StationCardVariant) => {
    const key = keyOf(item);
    return (
      <StationCardItem
        key={key}
        item={item}
        variant={variant}
        holderMachine={holderMachines[item.metadata.name]}
        cluster={clusterForStation(clusters, item.metadata.namespace)}
        node={nodeOf(item)}
        siteNode={siteNodeOf(item)}
        cameraReport={fleetByKey.get(key)?.annotations?.["rlark.io/cameras"]}
        admission={admissionOf(item)}
        labels={labelsOf(item)}
        powerNote={powerNoteOf(key)}
        siteDataState={
          publicInventory && fleetByKey.get(key)?.annotations?.["rlark.io/cameras"]
            ? "ready"
            : siteDataState
        }
        now={now}
        zh={zh}
        expanded={openKey === key}
        liveEnabled={cardLive}
        fps={fps}
        chosen={chosen.has(selectionKey(item))}
        actions={cardActions.get(key)!}
        powerPending={power.pending}
        powerRequest={power.requests[key]}
        restartPending={restart.pending}
        restartActiveLabel={restart.activeLabel}
        restartRequest={restart.requests[key]}
        restartObservation={restartObservationOf(item)}
        recheckPending={recheckKey === key}
        rejoinNotice={rejoinNotice[key]}
        rejoinTask={rejoinTasks[key]}
        onSubmitRejoin={() => submitRobotRejoin(item, key)}
        onManualRejoin={() => manualRobotRejoin(item)}
      />
    );
  };

  const renderRow = (item: StationItem) => {
    const key = keyOf(item);
    return (
      <StationInventoryRow
        key={key}
        item={item}
        cluster={clusterForStation(clusters, item.metadata.namespace)}
        node={nodeOf(item)}
        siteNode={siteNodeOf(item)}
        admission={admissionOf(item)}
        showAdmissions={showAdmissions}
        admissionsLoading={admissionsLoading}
        isHolder={isHolderItem(item)}
        chosen={chosen.has(selectionKey(item))}
        expanded={openKey === key}
        holderSwitch={holderSwitch(item)}
        now={now}
        zh={zh}
        onChoose={(checked) => choose(item, checked)}
        onToggle={() => toggleOpen(item)}
      />
    );
  };

  const phaseTabs = [
    { value: "", label: t("全部", "All") },
    { value: "Bound", label: t("在线", "Online") },
    { value: "Offline", label: t("离线", "Offline") },
    { value: "Conflict", label: t("冲突", "Conflicts") },
    { value: "Retired", label: t("已移除", "Retired") },
  ];
  const modes: [FleetViewMode, string][] = [
    ["table", t("列表", "List")],
    ["cards", t("卡片", "Cards")],
    ["wall", t("监控墙", "Camera wall")],
  ];
  const kpis = buildStationKpis(metaByKey, metrics, robotCount, zh);
  const toggleGroup = (id: string) => {
    setCollapsed((current) => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
    setCardPage(1);
  };
  const groupProps = (group: FleetGroup) => ({
    name: group.name,
    online: group.online,
    total: group.items.length,
    alerts: group.alerts,
    collapsed: collapsed.has(group.id),
    onToggle: () => toggleGroup(group.id),
    zh,
  });

  const overlays = (
    <StationOverlays
      zoom={zoom}
      detailItem={detailItem}
      detailsID={detailsID}
      clusters={clusters}
      nodesByKey={nodesByKey}
      siteDataState={siteDataState}
      actionError={actionError}
      deletePending={deletePending}
      admissionPending={admissionPending}
      heldRobots={heldRobots}
      power={power}
      restart={restart}
      fps={fps}
      now={now}
      zh={zh}
      toastHost={toastHost}
      stopHost={stopHost}
      siteNodeOf={siteNodeOf}
      admissionOf={admissionOf}
      labelsOf={labelsOf}
      powerNoteOf={powerNoteOf}
      onDismissZoom={closeZoom}
      onClosePanel={closePanel}
      onPowerPress={powerPress}
      onDelete={(item) => void removeRecord(item)}
      onReissue={(item) => void actAdmission(item, "reissue")}
      onRevoke={(item) => void actAdmission(item, "revoke")}
      onRefresh={() => {
        setActionError(undefined);
        void load();
      }}
      onOpenZoom={openZoom}
    />
  );

  return (
    <StationsSharedView
      role="admin"
      overlays={overlays}
      zh={zh}
      copy={c}
      phase={{
        value: phase,
        tabs: phaseTabs,
        count: (value) => stationsOfPhase(items, value).length,
        onChange: setPhase,
      }}
      view={{
        mode: view,
        onChange: changeView,
        modes,
        cardPageSize,
        onCardPageSize: (size) => { setCardPageSize(size); setCardPage(1); },
        cardLive,
        onCardLive: setCardLive,
        liveStreams,
        onLiveStreams: setLiveStreams,
        fps,
        onFps: setFps,
        cardPage: currentCardPage,
        cardPages,
        onCardPage: setCardPage,
      }}
      toolbar={{
        search,
        onSearch: setSearch,
        searchCount: visible.length,
        onRefresh: async () => {
          if (refreshing) return;
          setRefreshing(true);
          await load();
        },
        refreshing,
        clusters: orderedClusters,
        clusterID,
        onCluster: setClusterID,
        extras: (
          <>
            <button
              type="button"
              className="secondary-button station-operation-history"
              onClick={() => setShowNodeOperations((value) => !value)}
              disabled={!clusterID}
              aria-expanded={showNodeOperations}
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
              disabled={!clusters.length}
            >
              <KeyRound size={15} />
              {t("加入节点", "Add node")}
            </button>
          </>
        ),
        below: showNodeOperations && clusterID && (
          <NodeOperations key={clusterID} clusterID={clusterID} zh={zh} nodeAt={nodeAt} />
        ),
      }}
      error={error}
      filters={{
        kpis,
        summary: summaryFilter,
        onSummary: (id) => setSummaryFilter(id === summaryFilter ? "" : id),
        alertOnly,
        onAlertOnly: setAlertOnly,
        models,
        model,
        onModel: setModel,
        zones,
        zone,
        onZone: setZone,
        power: powerFilter,
        onPower: setPowerFilter,
        occupancy,
        onOccupancy: setOccupancy,
        sort,
        onSort: setSort,
        wallControls: view === "wall" && (
          <div className="stations-wall-controls">
            {wallKeys.size > 0 && (
              <button
                type="button"
                className="secondary-button"
                onClick={() => { setWallKeys(new Set()); setWallPage(1); }}
              >
                {t("显示全部机器人", "Show all robots")}
              </button>
            )}
            <FleetPagination page={currentWallPage} pageCount={wallPages} zh={zh} onPage={setWallPage} />
          </div>
        ),
      }}
      selection={
        view !== "wall" && (
          <StationsSelectionBar
            view={view}
            zh={zh}
            holderItems={holderItems}
            holderNode={holderNode}
            chosen={chosen}
            entries={entries}
            chosenEntries={chosenEntries}
            heldRobots={heldRobots}
            power={power}
            poseDesiredHome={poseDesiredHome}
            poseDesiredPending={poseDesiredPending}
            notHome={notHome}
            callsMuted={callsMuted}
            muting={muting}
            groups={groups}
            groupProps={groupProps}
            onChoose={choose}
            onSelectVisible={() =>
              setChosen((current) => new Set([...current, ...visibleRobots.map(selectionKey)]))
            }
            onClearChosen={() => setChosen(new Set())}
            onAddToWall={() => {
              setWallKeys((current) => new Set([...current, ...chosenItems.map(selectionKey)]));
              changeView("wall");
            }}
            onToggleDesiredPose={() => void toggleDesiredPose()}
            onMuteCalls={() => void muteCalls()}
          />
        )
      }
    >
      <StationsBodyContent
        loading={loading}
        refreshing={refreshing}
        itemsCount={items.length}
        view={view}
        wallItems={wallItems}
        visible={visible}
        unfolded={unfolded}
        metaByKey={metaByKey}
        nodesByKey={nodesByKey}
        chosen={chosen}
        groups={groups}
        cardKeys={cardKeys}
        collapsed={collapsed}
        fps={fps}
        currentWallPage={currentWallPage}
        now={now}
        zh={zh}
        recheckKey={recheckKey}
        labelsOf={labelsOf}
        isRobotItem={isRobotItem}
        isRobotPlace={isRobotPlace}
        isHolderItem={isHolderItem}
        holderSwitch={holderSwitch}
        restartBusy={(item) =>
          Boolean(
            outstandingRestart(restartObservationOf(item)) ||
              (restart.pending && restart.activeLabel === item.metadata.name),
          )
        }
        groupProps={groupProps}
        renderCard={renderCard}
        renderRow={renderRow}
        onChoose={choose}
        onPower={powerPress}
        onDetails={toggleOpen}
        onRecheck={(item) => void recheck(item)}
        onRejoin={(item) => submitRobotRejoin(item, keyOf(item))}
        onOpenZoom={openZoom}
      />
      <StationsAdmissionsSection
        showAdmissions={showAdmissions}
        admissionsLoading={admissionsLoading}
        recordAdmissions={recordAdmissions}
        clusters={clusters}
        admissionError={admissionError}
        zh={zh}
        onToggle={() => setShowAdmissions(!showAdmissions)}
        onJoin={onJoin}
        onChanged={() => load()}
      />
    </StationsSharedView>
  );
}
