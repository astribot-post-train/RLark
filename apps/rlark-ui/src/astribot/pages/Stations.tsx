import "../components/nodeNetwork.css";
import { useMemo, useRef } from "react";
import { Boxes, KeyRound, ListFilter } from "lucide-react";
import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import type { StationItem } from "../api";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { useRobotMachines } from "../components/useRobotMachines";
import { bilingual } from "../i18n";
import type { CameraView } from "../lib/cameras";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import { stationsOfPhase } from "../lib/nodeRemoval";
import { outstandingRestart } from "../lib/nodeRestart";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import type { FleetViewMode } from "../lib/stationFleet";
import { publicEdition } from "../lib/webBase";
import { FleetPagination } from "../components/FleetPagination";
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
import { StationsSharedView } from "./StationsSharedView";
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
import { useStationsViewState, useStationsViewSync } from "./useStationsViewState";
import "./Stations.css";
import "./StationsCards.css";
import "../components/controlPlaneBadge.css";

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
  const publicInventory = publicEdition();

  const { filters, viewState, selection, overlays: overlayState } = useStationsViewState();
  const data = useStationsData({ clusterID: filters.clusterID, publicInventory, zh });

  const detailItem = overlayState.openKey
    ? data.items.find((item) => keyOf(item) === overlayState.openKey)
    : undefined;
  const detailsID = detailItem
    ? `station-details-${detailItem.metadata.namespace}-${detailItem.metadata.name}`
    : "";
  const detailClusterID =
    detailItem && clusterForStation(data.clusters, detailItem.metadata.namespace)?.id;
  const admissions = useStationAdmissions({
    clusters: data.clusters,
    clusterID: filters.clusterID,
    admissionsScope: overlayState.showAdmissions ? "*" : detailClusterID || "",
  });

  const admissionOf = (item: StationItem) =>
    admissions.admissionsByKey.get(
      `${clusterForStation(data.clusters, item.metadata.namespace)?.id}/${item.metadata.name}`,
    );
  const holderMachines = useRobotMachines(!publicInventory && data.items.length > 0).machines;

  const fleet = useStationFleet({
    items: data.items,
    clusters: data.clusters,
    nodesByKey: data.nodesByKey,
    siteNodes: data.siteNodes,
    admissionsByKey: admissions.admissionsByKey,
    holderMachines,
    serverSummary: data.serverSummary,
    publicInventory,
    clusterID: filters.clusterID,
    phase: filters.phase,
    search: filters.search,
    summaryFilter: filters.summaryFilter,
    alertOnly: filters.alertOnly,
    model: filters.model,
    zone: filters.zone,
    powerFilter: filters.powerFilter,
    occupancy: filters.occupancy,
    sort: filters.sort,
    collapsed: viewState.collapsed,
    cardPage: viewState.cardPage,
    cardPageSize: viewState.cardPageSize,
    wallKeys: viewState.wallKeys,
    wallPage: viewState.wallPage,
    chosen: selection.chosen,
  });

  const view = useStationsViewSync({
    loading: data.loading,
    siteDataState: data.siteDataState,
    robotCount: fleet.robotCount,
    savedView: viewState.savedView,
    initialView: viewState.initialView,
    setInitialView: viewState.setInitialView,
    liveStreams: viewState.liveStreams,
    unfolded: fleet.unfolded,
    cardKeys: fleet.cardKeys,
    isRobotPlace: fleet.isRobotPlace,
  });

  const toggles = useRobotFleetToggles({
    heldRobots: fleet.heldRobots,
    chosenEntries: fleet.chosenEntries,
    nodesByKey: data.nodesByKey,
    zh,
    load: data.load,
  });

  const actions = useStationActions({
    items: data.items,
    clusters: data.clusters,
    nodesByKey: data.nodesByKey,
    setNodesByKey: data.setNodesByKey,
    siteDataState: data.siteDataState,
    siteDataStateOf: data.siteDataStateOf,
    publicInventory,
    now: data.now,
    zh,
    load: data.load,
    onJoin,
    isRobotItem: fleet.isRobotItem,
    siteNodeOf: data.siteNodeOf,
    admissionOf,
    labelsOf: fleet.labelsOf,
  });

  const openZoom = (item: StationItem, cameraView: CameraView, trigger: HTMLElement) =>
    overlayState.openZoom(item, cameraView, trigger, {
      siteNode: data.siteNodeOf(item),
      cameraAnnotation: fleet.fleetByKey.get(keyOf(item))?.annotations?.["rlark.io/cameras"],
      zh,
      camerasAvailable: publicInventory || data.siteDataStateOf(item) !== "unavailable",
    });

  const holderNode = (item: StationItem): CRDNode =>
    ({
      ...data.nodesByKey[keyOf(item)],
      metadata: {
        ...data.nodesByKey[keyOf(item)]?.metadata,
        name: item.metadata.name,
        namespace: item.metadata.namespace,
        labels: fleet.labelsOf(item),
      },
    }) as CRDNode;
  const holderSwitch = (item: StationItem) =>
    fleet.isHolderItem(item) ? (
      <RobotHolderSwitch
        node={holderNode(item)}
        machine={holderMachines[item.metadata.name]}
        zh={zh}
      />
    ) : null;

  const cardHandlers = useRef({
    powerPress: actions.powerPress,
    restartPress: actions.restartPress,
    recheck: actions.recheck,
    toggleOpen: overlayState.toggleOpen,
    openZoom,
  });
  cardHandlers.current = {
    powerPress: actions.powerPress,
    restartPress: actions.restartPress,
    recheck: actions.recheck,
    toggleOpen: overlayState.toggleOpen,
    openZoom,
  };
  const cardActions = useMemo(
    () =>
      new Map(
        fleet.places.map((item): [string, StationCardActions] => [
          keyOf(item),
          {
            press: (action, label) => cardHandlers.current.powerPress(item, action, label),
            start: () => void cardHandlers.current.restartPress(item),
            run: () => void cardHandlers.current.recheck(item),
            onToggle: () => cardHandlers.current.toggleOpen(item),
            onChoose: (checked) => selection.choose(item, checked),
            onZoom: (camera, trigger) => cardHandlers.current.openZoom(item, camera, trigger),
          },
        ]),
      ),
    [fleet.places, selection.choose],
  );

  const renderCard = (item: StationItem, variant: StationCardVariant) => {
    const key = keyOf(item);
    const cameraReport = fleet.fleetByKey.get(key)?.annotations?.["rlark.io/cameras"];
    return (
      <StationCardItem
        key={key}
        item={item}
        variant={variant}
        holderMachine={holderMachines[item.metadata.name]}
        cluster={clusterForStation(data.clusters, item.metadata.namespace)}
        node={data.nodeOf(item)}
        siteNode={data.siteNodeOf(item)}
        cameraReport={cameraReport}
        admission={admissionOf(item)}
        labels={fleet.labelsOf(item)}
        powerNote={fleet.powerNoteOf(key)}
        display={{
          siteDataState: publicInventory && cameraReport ? "ready" : data.siteDataStateOf(item),
          now: data.now,
          zh,
          expanded: overlayState.openKey === key,
          liveEnabled: viewState.cardLive,
          fps: viewState.fps,
          chosen: selection.chosen.has(selectionKey(item)),
        }}
        actions={cardActions.get(key)!}
        power={{ pending: actions.power.pending, request: actions.power.requests[key] }}
        restart={{
          pending: actions.restart.pending,
          activeLabel: actions.restart.activeLabel,
          request: actions.restart.requests[key],
          observation: fleet.restartObservationOf(item),
        }}
        recheckPending={actions.recheckKey === key}
        rejoin={{
          notice: actions.rejoinNotice[key],
          task: actions.rejoinTasks[key],
          onSubmit: () => actions.submitRobotRejoin(item, key),
          onManual: () => actions.manualRobotRejoin(item),
        }}
      />
    );
  };

  const renderRow = (item: StationItem) => {
    const key = keyOf(item);
    return (
      <StationInventoryRow
        key={key}
        item={item}
        cluster={clusterForStation(data.clusters, item.metadata.namespace)}
        node={data.nodeOf(item)}
        siteNode={data.siteNodeOf(item)}
        admission={admissionOf(item)}
        admissions={{ show: overlayState.showAdmissions, loading: admissions.admissionsLoading }}
        state={{
          isHolder: fleet.isHolderItem(item),
          chosen: selection.chosen.has(selectionKey(item)),
          expanded: overlayState.openKey === key,
          now: data.now,
          zh,
        }}
        holderSwitch={holderSwitch(item)}
        onChoose={(checked) => selection.choose(item, checked)}
        onToggle={() => overlayState.toggleOpen(item)}
      />
    );
  };

  const groupProps = (group: FleetGroup) => ({
    name: group.name,
    online: group.online,
    total: group.items.length,
    alerts: group.alerts,
    collapsed: viewState.collapsed.has(group.id),
    onToggle: () => viewState.toggleGroup(group.id),
    zh,
  });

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
  const recordAdmissions = filters.clusterID
    ? admissions.admissions.filter((entry) => entry.cluster_id === filters.clusterID)
    : admissions.admissions;

  const overlays = (
    <StationOverlays
      overlay={{
        zoom: overlayState.zoom,
        detailItem,
        detailsID,
        toastHost: overlayState.toastHost,
        stopHost: overlayState.stopHost,
        onDismissZoom: overlayState.closeZoom,
        onClosePanel: overlayState.closePanel,
        onOpenZoom: openZoom,
      }}
      data={{
        clusters: data.clusters,
        nodesByKey: data.nodesByKey,
        siteDataStateOf: data.siteDataStateOf,
        loadError: data.error,
        heldRobots: fleet.heldRobots,
        fps: viewState.fps,
        now: data.now,
        zh,
        siteNodeOf: data.siteNodeOf,
        admissionOf,
        labelsOf: fleet.labelsOf,
        powerNoteOf: fleet.powerNoteOf,
      }}
      actions={{
        actionError: actions.actionError,
        deletePending: actions.deletePending,
        admissionPending: actions.admissionPending,
        power: actions.power,
        restart: actions.restart,
        onPowerPress: actions.powerPress,
        onDelete: (item) => void actions.removeRecord(item),
        onReissue: (item) => void actions.actAdmission(item, "reissue"),
        onRevoke: (item) => void actions.actAdmission(item, "revoke"),
        onRefresh: () => {
          actions.setActionError(undefined);
          void data.load();
        },
      }}
    />
  );

  return (
    <StationsSharedView
      role="admin"
      overlays={overlays}
      zh={zh}
      copy={c}
      phase={{
        value: filters.phase,
        tabs: phaseTabs,
        count: (value) => stationsOfPhase(data.items, value).length,
        onChange: filters.setPhase,
      }}
      view={{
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
      }}
      toolbar={{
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
        extras: (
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
      error={[toggles.error, data.error].filter(Boolean).join(t("；", "; "))}
      filters={{
        kpis: buildStationKpis(fleet.metaByKey, fleet.metrics, fleet.robotCount, zh),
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
        wallControls: view === "wall" && (
          <div className="stations-wall-controls">
            {viewState.wallKeys.size > 0 && (
              <button
                type="button"
                className="secondary-button"
                onClick={() => {
                  viewState.setWallKeys(new Set());
                  viewState.setWallPage(1);
                }}
              >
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
        ),
      }}
      selection={
        view !== "wall" && (
          <StationsSelectionBar
            view={view}
            zh={zh}
            fleet={{
              holderItems: fleet.holderItems,
              holderNode,
              entries: fleet.entries,
              chosenEntries: fleet.chosenEntries,
              heldRobots: fleet.heldRobots,
            }}
            power={actions.power}
            toggles={{
              poseDesiredHome: toggles.poseDesiredHome,
              poseDesiredPending: toggles.poseDesiredPending,
              notHome: toggles.notHome,
              callsMuted: toggles.callsMuted,
              muting: toggles.muting,
              onToggleDesiredPose: () => void toggles.toggleDesiredPose(),
              onMuteCalls: () => void toggles.muteCalls(),
            }}
            selection={{
              chosen: selection.chosen,
              onChoose: selection.choose,
              onSelectVisible: () =>
                selection.setChosen(
                  (current) => new Set([...current, ...fleet.visibleRobots.map(selectionKey)]),
                ),
              onClearChosen: () => selection.setChosen(new Set()),
              onAddToWall: () => {
                viewState.setWallKeys(
                  (current) => new Set([...current, ...fleet.chosenItems.map(selectionKey)]),
                );
                viewState.changeView("wall");
              },
            }}
            groups={fleet.groups}
            groupProps={groupProps}
          />
        )
      }
    >
      <StationsBodyContent
        status={{
          loading: data.loading,
          refreshing: data.refreshing,
          itemsCount: data.items.length,
          now: data.now,
          zh,
        }}
        view={{
          mode: view,
          fps: viewState.fps,
          currentWallPage: fleet.currentWallPage,
          collapsed: viewState.collapsed,
          groupProps,
        }}
        fleet={{
          wallItems: fleet.wallItems,
          visible: fleet.visible,
          unfolded: fleet.unfolded,
          metaByKey: fleet.metaByKey,
          nodesByKey: data.nodesByKey,
          groups: fleet.groups,
          cardKeys: fleet.cardKeys,
          labelsOf: fleet.labelsOf,
          isRobotItem: fleet.isRobotItem,
          isRobotPlace: fleet.isRobotPlace,
          isHolderItem: fleet.isHolderItem,
          holderSwitch,
        }}
        selection={{ chosen: selection.chosen, onChoose: selection.choose }}
        actions={{
          recheckKey: actions.recheckKey,
          restartBusy: (item) =>
            Boolean(
              outstandingRestart(fleet.restartObservationOf(item)) ||
                (actions.restart.pending && actions.restart.activeLabel === item.metadata.name),
            ),
          onPower: actions.powerPress,
          onDetails: overlayState.toggleOpen,
          onRecheck: (item) => void actions.recheck(item),
          onRejoin: (item) => actions.submitRobotRejoin(item, keyOf(item)),
          onOpenZoom: openZoom,
        }}
        renderCard={renderCard}
        renderRow={renderRow}
      />
      <StationsAdmissionsSection
        showAdmissions={overlayState.showAdmissions}
        admissionsLoading={admissions.admissionsLoading}
        recordAdmissions={recordAdmissions}
        clusters={data.clusters}
        admissionError={admissions.admissionError}
        zh={zh}
        onToggle={() => overlayState.setShowAdmissions(!overlayState.showAdmissions)}
        onJoin={onJoin}
        onChanged={() => data.load()}
      />
    </StationsSharedView>
  );
}
