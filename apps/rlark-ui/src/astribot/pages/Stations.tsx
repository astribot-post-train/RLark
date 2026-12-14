import "../components/nodeNetwork.css";
import { desiredPoseView, robotPoseDesired } from "../lib/robotPose";
import { RobotHolderBar, RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { useRobotMachines } from "../components/useRobotMachines";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ComponentProps } from "react";
import { createPortal } from "react-dom";
import { AlertTriangle, Boxes, Check, ChevronDown, House, KeyRound, ListFilter, Server } from "lucide-react";
import { webBase } from "../lib/webBase";
import { ApiError } from "../../api";
import { clustersApi, nodesApi } from "../../backend";
import { nodeAdmissionsApi, selfHealApi, siteNodesApi, stationsApi, type StationItem, type StationSummary } from "../api";
import { stationDeletable, stationHasNodeUIDConflict, stationsOfPhase } from "../lib/nodeRemoval";
import { RefreshOverlay } from "../../components/shared";
import { useAutoRefresh, usePersistentState } from "../../hooks";
import type { Copy } from "../../i18n";
import type { ClusterSummary, CRDNode } from "../../types";
import { confirmInPage, useConfirmHost } from "../components/ConfirmDialog";
import { homeCaution, RobotControls, RobotStopButton } from "../components/RobotControls";
import { NodeName } from "../components/NodeName";
import { useNodeRestart } from "../components/useNodeRestart";
import { useNodeEvents } from "../components/useNodeEvents";
import { useRobotPower } from "../components/useRobotPower";
import { useRobotRejoin } from "../components/useRobotRejoin";
import { outstandingRestart, readNodeRestart, restartPhaseLabel } from "../lib/nodeRestart";
import { nodeLabel } from "../lib/displayName";
import { clusterForStation, stationPhase } from "../lib/stationDisplay";
import { type NodeJoinTarget } from "../lib/nodeJoin";
import { rejoinBusy, rejoinObservation } from "../lib/robotRejoinTask";
import { isControlPlaneLabels } from "../../utils/nodeVisibility";
import {admissionStateLabel, machineModel, type IssuedNodeAdmission, type NodeAdmission, type SiteNode} from "../lib/siteNodeDisplay";
import {type RobotPowerAction} from "../lib/robotPower.js";
import {robotPowerDesired} from "../lib/robotPower.js";
import {robotPowerAfter} from "../lib/robotPower.js";
import {isRobotNode} from "../lib/robotPower.js";
import {controlledRobot} from "../lib/robotPower.js";
import { DEFAULT_CAMERA_FPS, cameraCells, publishedCameras, type CameraCell, type CameraFps, type CameraView } from "../lib/cameras";
import { LIVE_STREAM_CHOICES, liveStreamLimit, type LiveStreamChoice } from "../lib/cameraLiveSettings";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import { BatchProgressPanel } from "../components/BatchProgressPanel";
import { computeFleetSummary, defaultViewModeForCount, extractStationMeta, filterAndSortFleetItems, matchesSummaryFilter, selectFleetSummary, stationCameraCells, type FleetOccupancyFilter, type FleetPowerFilter, type FleetSortKey, type FleetStation, type FleetViewMode } from "../lib/stationFleet";
import { CameraWallView, FleetPagination, WALL_PAGE_SIZE } from "./CameraWallView";
import { StationsTableView } from "./StationsTableView";
import { CameraPreviewDialog } from "./CameraPreviewDialog";
import { StationCard, type StationCardVariant } from "./StationCard";
import { StationDetailDialog } from "./StationDetailDialog";
import { StationDetailPanel } from "./StationDetailPanel";
import { CardGrid, StationGroup, StationGroupToggle, StationsSharedView, type SummaryFilter } from "./StationsSharedView";
import { AdmissionRecords, NodeOperations } from "./StationRecords";
import { stationFacts } from "../lib/stationDrawer";
import { shortUID, stationPhaseLabel, stationStatusClass } from "../lib/stationDisplay";
import "./Stations.css";
import "./StationsCards.css";
import "../components/controlPlaneBadge.css";

const VIEW_STORAGE_KEY = "rlark.stations.view";

interface FleetGroup {
  id: string;
  name: string;
  items: FleetStation[];
  online: number;
  alerts: number;
}

function savedViewMode(): FleetViewMode | null {
  try {
    const mode = localStorage.getItem(VIEW_STORAGE_KEY);
    return mode === "table" || mode === "cards" || mode === "wall" ? mode : null;
  } catch {
    return null;
  }
}

function indexNodes(nodes: CRDNode[]) {
  return Object.fromEntries(nodes.map((node) => [`${node.metadata.namespace}/${node.metadata.name}`, node]));
}

function keyOf(item: StationItem) {
  return `${item.metadata.namespace}/${item.metadata.name}`;
}

function selectionKey(item: StationItem) {
  return `${keyOf(item)}/${item.spec.nodeUID}`;
}

function OperationToast({
  state,
  inDialog,
  pendingTitle,
  pendingBody,
  failedTitle,
  sentTitle,
  zh,
}: {
  state: { pending: boolean; failed: boolean; message: string; clear: () => void };
  inDialog: boolean;
  pendingTitle: string;
  pendingBody: string;
  failedTitle: string;
  sentTitle: string;
  zh: boolean;
}) {
  return (
    <div className={`stations-power-toast${inDialog ? " stations-power-toast-in-dialog" : ""}${state.failed ? " is-error" : ""}`} role={state.failed ? "alert" : "status"}>
      <span className={`stations-power-toast-icon${state.pending ? " is-pending" : ""}`} aria-hidden="true">
        {state.pending ? <span className="stations-power-spinner" /> : state.failed ? <AlertTriangle size={16} /> : <Check size={16} />}
      </span>
      <div className="stations-power-toast-copy">
        <strong>{state.pending ? pendingTitle : state.failed ? failedTitle : sentTitle}</strong>
        <p>{state.pending ? pendingBody : state.message}</p>
      </div>
      {!state.pending && <button type="button" className="stations-power-toast-close" onClick={state.clear} aria-label={zh ? "关闭" : "Dismiss"}>×</button>}
    </div>
  );
}

export function StationsPage({ copy: c, onJoin, onModels }: { copy: Copy; onJoin: (reissued?: IssuedNodeAdmission, sshJoin?: NodeJoinTarget) => void; onModels?: () => void }) {
  const zh = c.nav.overview === "总览";
  const publicInventory = webBase() === "/rlark";
  const [items, setItems] = useState<StationItem[]>([]);
  const [clusters, setClusters] = useState<ClusterSummary[]>([]);
  // The Nodes by "<namespace>/<name>", for the display names of the site nodes.
  const [nodesByKey, setNodesByKey] = useState<Record<string, CRDNode>>({});
  const [muting, setMuting] = useState(false);
  const [clusterID, setClusterID] = useState("");
  const [phase, setPhase] = useState("");
  const [search, setSearch] = useState("");
  const [serverSummary, setServerSummary] = useState<StationSummary>();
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
  const [storedLiveStreams, setLiveStreams] = usePersistentState<LiveStreamChoice>("rlark.stations.liveStreams", "all");
  const liveStreams: LiveStreamChoice = (LIVE_STREAM_CHOICES as readonly (number | "all")[]).includes(storedLiveStreams) ? storedLiveStreams : "all";
  const [fps, setFps] = usePersistentState<CameraFps>("rlark.stations.cameraFps", DEFAULT_CAMERA_FPS);
  const [wallKeys, setWallKeys] = useState<Set<string>>(new Set());
  const [wallPage, setWallPage] = useState(1);
  const [showAdmissions, setShowAdmissions] = useState(false);
  const [admissionsLoading, setAdmissionsLoading] = useState(false);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  // Per "<clusterID>/<nodeName>": the Gateway's site-node view; and the admissions of the clusters shown.
  const [siteNodes, setSiteNodes] = useState<Record<string, SiteNode>>({});
  const [admissions, setAdmissions] = useState<NodeAdmission[]>([]);
  const [admissionError, setAdmissionError] = useState("");
  const [siteDataState, setSiteDataState] = useState<"loading" | "ready" | "unavailable">("loading");
  const [showNodeOperations, setShowNodeOperations] = useState(false);
  const [deletePending, setDeletePending] = useState("");
  const [admissionPending, setAdmissionPending] = useState<{ key: string; kind: "reissue" | "revoke" }>();
  const [actionError, setActionError] = useState<{ key: string; message: string }>();
  // The station whose recovery re-check is loading; re-check runs the page's normal load instead of a second reader.
  const [recheckKey, setRecheckKey] = useState("");
  const [chosen, setChosen] = useState<Set<string>>(new Set());
  // One station is open at a time; its detail spans the row below its card. Every station starts closed.
  const [openKey, setOpenKey] = useState("");
  const [zoom, setZoom] = useState<{ item: StationItem; view: CameraView; cell?: CameraCell; trigger: HTMLElement }>();
  const [now, setNow] = useState(() => Date.now());
  // The dialog keeps showing the last known record for its key even when a filter would hide the row.
  const detailItem = openKey ? items.find((item) => keyOf(item) === openKey) : undefined;
  const detailsID = detailItem ? `station-details-${detailItem.metadata.namespace}-${detailItem.metadata.name}` : "";
  // The power toast portals into the top-most dialog's host so the fixed page toast is not hidden behind the
  // native top layer; with no dialog open it stays the page's own fixed corner toast.
  const [toastHost, setToastHost] = useState<HTMLElement | null>(null);
  const confirmHost = useConfirmHost();
  const stopHost = confirmHost ?? toastHost;
  const activeRequest = useRef<AbortController | null>(null);

  const load = async () => {
    setLoading(true);
    setError("");
    activeRequest.current?.abort();
    const controller = new AbortController();
    const { signal } = controller;
    activeRequest.current = controller;

    const loadStations = async () => {
      const result: StationItem[] = [];
      const tokens = new Set<string>();
      let next: string | undefined;
      do {
        // The sorted inventory includes Node labels and camera metadata in each station.
        const response = await stationsApi.list({ sort: publicInventory ? "name" : undefined, cluster_id: clusterID || undefined, limit: "200", continue: next }, signal);
        result.push(...response.items);
        next = response.continue || undefined;
        if (next && tokens.has(next)) throw new Error(zh ? "场站分页游标重复" : "Repeated station page cursor");
        if (next) tokens.add(next);
      } while (next);
      return result;
    };

    if (!publicInventory) void stationsApi.summary(clusterID || undefined, signal)
      .then((result) => { if (!signal.aborted) setServerSummary(result); })
      .catch(() => { if (!signal.aborted) setServerSummary(undefined); });

    try {
      if (publicInventory) {
        const records = await loadStations();
        if (!signal.aborted) {
          setItems(records);
          setSiteDataState("unavailable");
        }
        return;
      }
      const [records, latestClusters, nodes] = await Promise.all([
        loadStations(), clustersApi.list<ClusterSummary>(), nodesApi.list(),
      ]);
      if (signal.aborted) return;
      setClusters(latestClusters);
      setNodesByKey(indexNodes(nodes));
      setItems(records);
      void loadSiteData(latestClusters, signal);
    } catch (reason) {
      if (!signal.aborted) setError(publicInventory && reason instanceof ApiError
        ? (zh ? `场站列表加载失败（HTTP ${reason.status}）` : `Station list failed to load (HTTP ${reason.status})`)
        : (reason as Error).message);
    } finally {
      if (!signal.aborted) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  };

  const loadSiteData = async (latestClusters: ClusterSummary[], signal: AbortSignal) => {
    setSiteDataState((current) => current === "ready" ? current : "loading");
    const targets = latestClusters.filter((cluster) => (!clusterID || cluster.id === clusterID) && !cluster.agentNamespaceConflict);
    const results = await Promise.allSettled(targets.map((cluster) => siteNodesApi.list(cluster.id, signal)));
    if (signal.aborted) return;
    const nextNodes: Record<string, SiteNode> = {};
    for (const result of results) {
      if (result.status === "fulfilled") {
        for (const node of result.value.items) nextNodes[`${node.cluster_id}/${node.node_name}`] = node;
      }
    }
    setSiteNodes(nextNodes);
    setSiteDataState(results.some((result) => result.status === "rejected") ? "unavailable" : "ready");
  };

  const detailClusterID = detailItem && clusterForStation(clusters, detailItem.metadata.namespace)?.id;
  const admissionsScope = showAdmissions ? "*" : detailClusterID || "";
  useEffect(() => {
    if (!admissionsScope) {
      setAdmissionsLoading(false);
      return;
    }
    const controller = new AbortController();
    const { signal } = controller;
    const targets = clusters.filter((cluster) => !cluster.agentNamespaceConflict &&
      (admissionsScope === "*" ? !clusterID || cluster.id === clusterID : cluster.id === admissionsScope));
    setAdmissionsLoading(true);
    setAdmissionError("");
    void Promise.allSettled(targets.map((cluster) => nodeAdmissionsApi.list(cluster.id, signal))).then((results) => {
      if (signal.aborted) return;
      const fresh: NodeAdmission[] = [];
      let failure = "";
      const refreshed = new Set<string>();
      results.forEach((result, index) => {
        if (result.status === "fulfilled") {
          refreshed.add(targets[index].id);
          fresh.push(...result.value.items);
        } else failure = (result.reason as Error).message;
      });
      setAdmissions((current) => [...current.filter((entry) => !refreshed.has(entry.cluster_id)), ...fresh]);
      setAdmissionError(failure);
      setAdmissionsLoading(false);
    });
    return () => controller.abort();
  }, [admissionsScope, clusterID, clusters]);

  useEffect(() => {
    setServerSummary(undefined);
    void load();
    return () => activeRequest.current?.abort();
    // Cluster changes replace the snapshot.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [clusterID]);
  useAutoRefresh(() => load(), 30000);
  useNodeEvents((nodes, gone) => setNodesByKey((current) => {
    const next = { ...current, ...indexNodes(nodes) };
    for (const key of gone) delete next[key];
    return next;
  }), !publicInventory);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 15000);
    return () => window.clearInterval(timer);
  }, []);
  useEffect(() => setNow(Date.now()), [items]);
  useEffect(() => {
    if (!openKey && !zoom) {
      setToastHost(null);
      return;
    }
    // Two frames: the dialog mounts and calls showModal, then the top layer is live and the host is queryable.
    let raf2 = 0;
    const raf1 = window.requestAnimationFrame(() => {
      raf2 = window.requestAnimationFrame(() => {
        setToastHost(document.querySelector(".station-detail-dialog[open] > .station-toast-host, .station-camera-dialog[open] .station-toast-host"));
      });
    });
    return () => {
      window.cancelAnimationFrame(raf1);
      window.cancelAnimationFrame(raf2);
    };
  }, [openKey, zoom]);

  // A robot keeps its name while its Node is away (it changes hands).
  const lastNodes = useRef<Record<string, CRDNode>>({});
  Object.assign(lastNodes.current, nodesByKey);
  const nodeAt = (namespace: string, name: string) => lastNodes.current[`${namespace}/${name}`] ?? { metadata: { name } };
  const nodeOf = (item: StationItem) => publicInventory ? { metadata: item.metadata } : nodeAt(item.metadata.namespace, item.metadata.name);
  const siteNodeOf = (item: StationItem) => siteNodes[`${clusterForStation(clusters, item.metadata.namespace)?.id}/${item.metadata.name}`];
  const admissionsByKey = useMemo(() => new Map(admissions.map((entry) => [`${entry.cluster_id}/${entry.node_name}`, entry])), [admissions]);
  const admissionOf = (item: StationItem) => admissionsByKey.get(`${clusterForStation(clusters, item.metadata.namespace)?.id}/${item.metadata.name}`);
  // Prefer the management Node for live power labels. The site view supplies identity and camera metadata.
  const holderMachines = useRobotMachines(!publicInventory && items.length > 0).machines;
  const robotPlaces = useRef(new Map<string, StationItem>());
  // The records, and the place of a robot whose record is away while it changes hands (its Machine stays).
  const places = useMemo(() => {
    const present = new Set(items.map(keyOf));
    const away = [...robotPlaces.current].filter(([key, item]) => !present.has(key) && holderMachines[item.metadata.name] && (!clusterID || clusterForStation(clusters, item.metadata.namespace)?.id === clusterID));
    return [...items, ...away.map(([, item]): StationItem => ({ ...item, status: { ...item.status, node: { ...item.status?.node, state: "Offline" } } }))];
  }, [items, holderMachines, clusterID, clusters]);
  const fleet = useMemo(() => places.map((item): FleetStation => {
    const cluster = clusterForStation(clusters, item.metadata.namespace);
    const site = siteNodes[`${cluster?.id}/${item.metadata.name}`];
    const admission = admissionsByKey.get(`${cluster?.id}/${item.metadata.name}`);
    const node = nodesByKey[keyOf(item)];
    return {
      ...item, clusterName: cluster?.name, clusterID: cluster?.id,
      labels: { ...(publicInventory ? item.metadata.labels : undefined), ...admission?.labels, ...site?.labels, ...node?.status?.observedNodeLabels, ...node?.metadata.labels },
      annotations: publicInventory ? item.metadata.annotations : node?.metadata.annotations, site,
    };
  }), [places, clusters, siteNodes, admissionsByKey, nodesByKey, publicInventory]);
  for (const item of fleet) if (item.labels?.["rlark.io/robot-model"]) robotPlaces.current.set(keyOf(item), item);
  const fleetByKey = useMemo(() => new Map(fleet.map((item) => [keyOf(item), item])), [fleet]);
  const metaByKey = useMemo(() => new Map(fleet.map((item) => [keyOf(item), extractStationMeta(item)])), [fleet]);
  const labelsOf = (item: StationItem) => fleetByKey.get(keyOf(item))?.labels;
  const isRobotItem = (item: StationItem) => isRobotNode(labelsOf(item)) && stationPhase(item) !== "Retired";
  // A robot's place on the page is its own whoever holds it and whether or not it is there: one seen once keeps it.
  const isRobotPlace = (item: StationItem) => (robotPlaces.current.has(keyOf(item)) || Boolean(holderMachines[item.metadata.name])) && stationPhase(item) !== "Retired";
  // The restart records a Node carries: its own labels and annotations, as the page's node list has them. Keeping an
  // older request visible is what stops a second, untracked request being queued over it.
  const restartObservationOf = (item: StationItem) => {
    const node = nodesByKey[keyOf(item)];
    return readNodeRestart(node?.metadata?.labels, node?.metadata?.annotations);
  };
  const powerNoteOf = (key: string) =>
    nodesByKey[key]?.metadata.annotations?.["rlark.io/power"] ?? fleetByKey.get(key)?.annotations?.["rlark.io/power"];

  const localSummary = useMemo(() => computeFleetSummary(fleet, clusters), [fleet, clusters]);
  const metrics = selectFleetSummary(serverSummary, localSummary);
  const robotCount = metrics.robots;
  const [initialView, setInitialView] = useState<FleetViewMode>();
  const view = savedView ?? initialView ?? defaultViewModeForCount(robotCount, null);
  useEffect(() => {
    // Site-node labels may identify robots that are missing from an older Gateway's enrollment summary.
    if (!loading && siteDataState !== "loading" && !initialView) {
      setInitialView(defaultViewModeForCount(robotCount, null));
    }
  }, [loading, siteDataState, initialView, robotCount]);
  const changeView = (mode: FleetViewMode) => {
    setSavedView(mode);
    try { localStorage.setItem(VIEW_STORAGE_KEY, mode); } catch { /* The current view is still available. */ }
  };
  const visible = useMemo(() => {
    // Keep the existing visible-name and system UUID search alongside the fleet filters.
    const query = search.trim().toLocaleLowerCase();
    const candidates = !query ? fleet : fleet.filter((item) => {
      const node = nodesByKey[keyOf(item)];
      const meta = metaByKey.get(keyOf(item))!;
      return [item.metadata.name, item.metadata.namespace, item.clusterName, item.spec.nodeUID,
        item.status?.observation?.systemUUID, node && nodeLabel(node), meta.model, meta.zone]
        .some((value) => value?.toLocaleLowerCase().includes(query));
    });
    return filterAndSortFleetItems(candidates, { cluster: clusterID, model, zone, power: powerFilter, occupancy, alertOnly, sort }, clusters)
      .filter((item) => {
        const itemPhase = stationPhase(item);
        if (phase && itemPhase !== phase) return false;
        return matchesSummaryFilter(metaByKey.get(keyOf(item))!, itemPhase, summaryFilter, isRobotPlace(item));
      });
  }, [fleet, nodesByKey, metaByKey, search, phase, clusterID, model, zone, powerFilter, occupancy, alertOnly, sort, clusters, summaryFilter]);
  const models = [...new Set([...metaByKey.values()].map((meta) => meta.model).filter(Boolean))].sort();
  const zones = [...new Set([...metaByKey.values()].map((meta) => meta.zone).filter(Boolean))].sort();
  const groupOf = (item: FleetStation) => item.clusterID ?? item.metadata.namespace;
  const robotClusterIDs = useMemo(() => new Set(fleet.filter(isRobotPlace).map(groupOf)), [fleet]);
  const orderedClusters = useMemo(
    () => [...clusters].sort((a, b) => Number(robotClusterIDs.has(b.id)) - Number(robotClusterIDs.has(a.id)) || a.name.localeCompare(b.name)),
    [clusters, robotClusterIDs],
  );
  const groups = new Map<string, FleetGroup>();
  const groupedItems = [...visible].sort((a, b) => Number(robotClusterIDs.has(groupOf(b))) - Number(robotClusterIDs.has(groupOf(a)))
    || (sort === "name" ? groupOf(a).localeCompare(groupOf(b)) : 0));
  for (const item of groupedItems) {
    const id = groupOf(item);
    const group = groups.get(id) ?? { id, name: item.clusterName ?? item.metadata.namespace, items: [], online: 0, alerts: 0 };
    group.items.push(item);
    if (stationPhase(item) === "Bound") group.online++;
    if (metaByKey.get(keyOf(item))!.alertSeverity) group.alerts++;
    groups.set(id, group);
  }
  const unfolded = groupedItems.filter((item) => !collapsed.has(groupOf(item)));
  const cardPages = Math.max(1, Math.ceil(unfolded.length / cardPageSize));
  const currentCardPage = Math.min(cardPage, cardPages);
  const cardKeys = new Set(unfolded.slice((currentCardPage - 1) * cardPageSize, currentCardPage * cardPageSize).map(keyOf));
  const liveLimit = liveStreamLimit(liveStreams, unfolded.filter((item) => cardKeys.has(keyOf(item)) && isRobotPlace(item)).length);
  // The camera wall streams every cell of its grid and sets its own maximum.
  useLayoutEffect(() => {
    if (view !== "wall") cameraMediaScheduler.setMaxLiveStreams(liveLimit);
  }, [view, liveLimit]);
  useEffect(() => { setCardPage(1); setWallPage(1); }, [phase, search, model, zone, powerFilter, occupancy, alertOnly, sort, clusterID, summaryFilter]);

  const choose = useCallback((item: StationItem, checked: boolean) => {
    setChosen((current) => {
      const next = new Set(current);
      if (checked) next.add(selectionKey(item));
      else next.delete(selectionKey(item));
      return next;
    });
  }, []);
  const visibleRobots = visible.filter(isRobotItem);
  const wallItems = wallKeys.size ? fleet.filter((item) => isRobotItem(item) && wallKeys.has(selectionKey(item))) : visibleRobots;
  const wallPages = Math.max(1, Math.ceil(wallItems.length / WALL_PAGE_SIZE));
  const currentWallPage = Math.min(wallPage, wallPages);
  // The robots that pass between their vendor and RLark: one its vendor holds is not RLark's to command and is chosen here all the same.
  const isHolderItem = (item: StationItem) => Boolean(labelsOf(item)?.["rlark.io/robot-holder"]) && stationPhase(item) !== "Retired";
  const holderItems = visible.filter(isHolderItem);
  const holderNode = (item: StationItem): CRDNode => ({ ...nodesByKey[keyOf(item)], metadata: { ...nodesByKey[keyOf(item)]?.metadata, name: item.metadata.name, namespace: item.metadata.namespace, labels: labelsOf(item) } } as CRDNode);
  const holderSwitch = (item: StationItem) => isHolderItem(item) ? <RobotHolderSwitch node={holderNode(item)} machine={holderMachines[item.metadata.name]} zh={zh} /> : null;
  const chosenItems = visibleRobots.filter((item) => chosen.has(selectionKey(item)));
  const robotOf = (item: FleetStation) => ({ key: keyOf(item), node: item.metadata.name, namespace: item.metadata.namespace, labels: item.labels, powerNote: item.annotations?.["rlark.io/power"] });
  const entries = visibleRobots.map(robotOf);
  // Every robot RLark holds, whatever the page is filtered to: those whose Node there is and that were not removed.
  const retired = new Set(items.filter((item) => stationPhase(item) === "Retired").map(keyOf));
  const heldRobots = [...new Map([...Object.values(nodesByKey).map(controlledRobot), ...fleet.filter((item) => publicInventory || nodesByKey[keyOf(item)]).map(robotOf)]
    .map((robot) => [robot.key, robot])).values()].filter((robot) => isRobotNode(robot.labels) && !retired.has(robot.key));
  const chosenEntries = chosenItems.map(robotOf);
  // Declarative desired call mute (rlark.io/robot-call-mute): applies to every held robot without selection.
  // Lit = every held robot muted (red lamp only, no voice for both manual and repair calls). A press sets all of them to
  // the one state it shows next, so a partly muted fleet is muted, never unmuted, by it.
  const [muteOverride, setMuteOverride] = useState<boolean>();
  const [poseDesiredPending, setPoseDesiredPending] = useState(false);
  const [poseDesiredOverride, setPoseDesiredOverride] = useState<boolean>();
  const serverMuted = heldRobots.length > 0 && heldRobots.every((robot) => (nodesByKey[robot.key]?.metadata?.labels ?? robot.labels)?.["rlark.io/robot-call-mute"] === "true");
  useEffect(() => {
    if (muteOverride !== undefined && serverMuted === muteOverride) setMuteOverride(undefined);
  }, [muteOverride, serverMuted]);
  const callsMuted = muteOverride ?? serverMuted;
  const applyToRobots = async (
    robots: { node: string; namespace: string }[],
    nextValue: boolean,
    write: (robot: { node: string; namespace: string }) => Promise<unknown>,
    setPending: (pending: boolean) => void,
    setOverride: (value: boolean | undefined) => void,
  ) => {
    setPending(true);
    setOverride(nextValue);
    const results = await Promise.allSettled(robots.map(write));
    const failed = results.flatMap((result, index) => result.status === "rejected" ? [`${robots[index].node}: ${(result.reason as Error).message}`] : []);
    setPending(false);
    // load() clears the page error first, so refusals are shown after it starts.
    void load();
    if (failed.length) {
      setOverride(undefined);
      setError(failed.join(zh ? "；" : "; "));
    }
  };
  const muteCalls = () => applyToRobots(
    heldRobots,
    !callsMuted,
    (robot) => stationsApi.setRobotCallMute(robot.node, robot.namespace, !callsMuted),
    setMuting,
    setMuteOverride,
  );
  // Declarative desired pose (rlark.io/robot-pose=home.<when>) for the chosen robots: they keep homing by themselves whenever
  // idle, so turning it on asks first, as a one-shot home of several robots does.
  // Lit only while every chosen robot is wanted home and none left it (taken over): otherwise a press asks home of all.
  const serverPoseHome = chosenEntries.length > 0 && chosenEntries.every((robot) => {
    const labels = nodesByKey[robot.key]?.metadata?.labels ?? robot.labels;
    return robotPoseDesired(labels) === "home" && labels?.["rlark.io/pose-state"] !== "released";
  });
  // The chosen robots wanted home that are not there, each with why.
  const notHome = chosenEntries.flatMap((robot) => {
    const metadata = nodesByKey[robot.key]?.metadata;
    const view = desiredPoseView(metadata?.labels ?? robot.labels, metadata?.annotations?.["rlark.io/power"] ?? robot.powerNote, zh);
    return view && !view.home ? [`${robot.node}：${view.text}`] : [];
  });
  useEffect(() => {
    if (poseDesiredOverride !== undefined && serverPoseHome === poseDesiredOverride) setPoseDesiredOverride(undefined);
  }, [poseDesiredOverride, serverPoseHome]);
  const poseDesiredHome = poseDesiredOverride ?? serverPoseHome;
  const toggleDesiredPose = async () => {
    const nextHome = !poseDesiredHome;
    const label = zh ? `期望回位：${chosenEntries.length} 台` : `Want home: ${chosenEntries.length} robots`;
    if (nextHome && !await confirmInPage(`${label}\n\n${chosenEntries.map((robot) => robot.node).join(zh ? "、" : ", ")}\n${zh ? "它们空闲时会自己回位，直到取消。" : "They home by themselves whenever idle until this is turned off."}${homeCaution(zh)}`, label, zh, true)) return;
    await applyToRobots(
      chosenEntries,
      nextHome,
      (robot) => stationsApi.setRobotPose(robot.node, robot.namespace, nextHome ? "home" : ""),
      setPoseDesiredPending,
      setPoseDesiredOverride,
    );
  };
  const recordAdmissions = clusterID ? admissions.filter((entry) => entry.cluster_id === clusterID) : admissions;

  const focusExpander = (item: StationItem) => window.requestAnimationFrame(() => document.getElementById(`station-expand-${item.metadata.namespace}-${item.metadata.name}`)?.focus());
  const closePanel = (item: StationItem) => {
    setOpenKey("");
    focusExpander(item);
  };
  const toggleOpen = (item: StationItem) => {
    const key = keyOf(item);
    if (openKey === key) closePanel(item);
    else setOpenKey(key);
  };

  const openZoom = (item: StationItem, view: CameraView, trigger: HTMLElement) => {
    const cells = cameraCells(publishedCameras(siteNodeOf(item)?.cameras ?? fleetByKey.get(keyOf(item))?.annotations?.["rlark.io/cameras"]), zh, publicInventory || siteDataState !== "unavailable");
    setZoom({ item, view, cell: cells.find((cell) => cell.view === view), trigger });
  };
  const closeZoom = () => {
    const trigger = zoom?.trigger;
    setZoom(undefined);
    window.requestAnimationFrame(() => trigger?.focus());
  };

  const removeRecord = async (item: StationItem) => {
    const itemCluster = clusterForStation(clusters, item.metadata.namespace);
    const key = keyOf(item);
    const hasNode = key in nodesByKey;
    const uidConflict = stationHasNodeUIDConflict(item);
    if (deletePending || !itemCluster || !stationDeletable(item, hasNode) || !await confirmInPage(uidConflict ? (zh ? `清除 ${item.metadata.name} 的旧场站登记？\n\n同名新节点会保留。` : `Clear the old enrollment for ${item.metadata.name}?\n\nThe replacement Node will be preserved.`) : zh
      ? `删除场站节点记录 ${item.metadata.name}（节点 UID ${item.spec.nodeUID.slice(0, 8)}）？\n\n删除后不能恢复；这个名字的节点如果还在上报，会按新机器重新登记。`
      : `Delete the site node record ${item.metadata.name} (Node UID ${item.spec.nodeUID.slice(0, 8)})?\n\nIt cannot be brought back; a node of the name that still reports registers again as a new machine.`, uidConflict ? (zh ? "清除" : "Clear") : zh ? "删除" : "Delete", zh)) return;
    setDeletePending(key);
    setError("");
    try {
      if (uidConflict && item.metadata.uid) {
        await selfHealApi.forgetConflictingStation(item.metadata.name, itemCluster.id, item.metadata.uid);
      } else if (!uidConflict) {
        await selfHealApi.deleteStation(item.metadata.name, itemCluster.id);
      }
      await load();
    } catch (reason) {
      setError((reason as Error).message);
    } finally {
      setDeletePending("");
    }
  };

  const actAdmission = async (item: StationItem, kind: "reissue" | "revoke") => {
    const itemCluster = clusterForStation(clusters, item.metadata.namespace);
    const key = keyOf(item);
    if (!itemCluster || admissionPending || deletePending === key) return;
    if (kind === "revoke" && !await confirmInPage(zh ? `作废 ${item.metadata.name} 的入网码？` : `Revoke the join code of ${item.metadata.name}?`, zh ? "作废" : "Revoke", zh)) return;
    setAdmissionPending({ key, kind });
    setActionError(undefined);
    try {
      if (kind === "reissue") onJoin(await nodeAdmissionsApi.reissue(item.metadata.name, itemCluster.id));
      else await nodeAdmissionsApi.revoke(item.metadata.name, itemCluster.id);
      await load();
    } catch (reason) {
      setActionError({ key, message: (reason as Error).message });
    } finally {
      setAdmissionPending(undefined);
    }
  };

  // Small batches read their affected Nodes by name. Larger batches refresh the Node list once per observation round.
  // Both update the cache that supplies the tiles, detail views, and fleet counts.
  const observeRobotPower = async (targets: { key: string; node: string; namespace: string }[]) => {
    const nodes: Record<string, CRDNode> = {};
    await Promise.all(targets.map(async (target) => {
      try {
        const node = await nodesApi.get(target.node, { namespace: target.namespace });
        nodes[target.key] = node;
      } catch {
        // Unreadable now; the bounded observation tries again on its next tick.
      }
    }));
    setNodesByKey((current) => ({ ...current, ...nodes }));
    return nodes;
  };
  const refreshRobotPowerNodes = async () => {
    const nodes = indexNodes(await nodesApi.list());
    setNodesByKey(nodes);
    return nodes;
  };
  // The public list has no management Node to watch. The write's own status is the receipt.
  const power = useRobotPower(zh, load, publicInventory ? undefined : { observe: observeRobotPower }, publicInventory ? {} : { onCoalescedRefresh: refreshRobotPowerNodes });
  const restart = useNodeRestart(zh, () => load());
  const { rejoinNotice, rejoinTasks, submitRobotRejoin } = useRobotRejoin({
    items, clusters, siteDataState, now, zh, isRobotItem, siteNodeOf, admissionOf, labelsOf,
  });

  const count = (value: string) => stationsOfPhase(items, value).length;
  const phaseTabs = [
    { value: "", label: zh ? "全部" : "All" },
    { value: "Bound", label: zh ? "在线" : "Online" },
    { value: "Offline", label: zh ? "离线" : "Offline" },
    { value: "Conflict", label: zh ? "冲突" : "Conflicts" },
    { value: "Retired", label: zh ? "已移除" : "Retired" },
  ];

  const powerToast = <OperationToast
    state={power}
    inDialog={Boolean(toastHost)}
    pendingTitle={zh ? `正在下发：${power.activeLabel || "命令"}` : `Sending: ${power.activeLabel || "command"}`}
    pendingBody={zh ? "请稍候，命令正在发送…" : "Sending the command…"}
    failedTitle={zh ? "操作失败" : "Action failed"}
    sentTitle={zh ? "操作已下发" : "Action sent"}
    zh={zh}
  />;
  const restartToast = <OperationToast
    state={restart}
    inDialog={Boolean(toastHost)}
    pendingTitle={zh ? `正在提交整机重启：${restart.activeLabel || "节点"}` : `Submitting the restart: ${restart.activeLabel || "Node"}`}
    pendingBody={zh ? "请稍候，正在确认节点身份并写入重启请求…" : "Confirming the Node's identity and writing the restart request…"}
    failedTitle={zh ? "整机重启未提交" : "Restart not submitted"}
    sentTitle={zh ? "整机重启已提交" : "Restart submitted"}
    zh={zh}
  />;
  const stopAll = <div className="stations-stop-all"><RobotStopButton robots={heldRobots} zh={zh} all /></div>;
  const powerPress = (item: StationItem, action: RobotPowerAction, label: string) => {
    void power.set([{ key: keyOf(item), node: item.metadata.name, namespace: item.metadata.namespace }], { desired: robotPowerAfter(action, robotPowerDesired(labelsOf(item))), action, label });
  };

  // The recovery entry of a station the plane does not see as Bound: re-read the node, the site network and the
  // admissions through the page's own load.
  const recheck = async (item: StationItem) => {
    if (recheckKey) return;
    setRecheckKey(keyOf(item));
    setActionError(undefined);
    try {
      await load();
    } finally {
      setRecheckKey("");
    }
  };

  // The explicit manual fallback: Add node's machine workspace, with the station's cluster preselected.
  const manualRobotRejoin = (item: StationItem) => {
    const cluster = clusterForStation(clusters, item.metadata.namespace);
    onJoin(undefined, { ...(cluster ? { clusterID: cluster.id } : {}), method: "machines" });
  };

  // A whole-machine restart is written as one one-shot Node label, never as a command: the robot's node tuner keeps
  // its own node-profile, occupancy and emergency-stop guards, and the console only follows the records it publishes.
  const restartPress = async (item: StationItem) => {
    if (restart.pending) return;
    const name = item.metadata.name;
    if (!await confirmInPage(zh
      ? `整机重启 ${name}？\n\n这会写入一次性 Node 标签 rlark.io/restart-request：robot tuner 会停驱动、下电并重启整机一次；节点只差 kubelet 重启（node-profile-state 为 kubelet-restart-required）时只重启 kubelet，不下电。它的节点配置、占用（Run 或设备会话）与急停守卫仍然生效，可能排队或拒绝。\n\n请确认现场有人、机器人周围安全、急停可及；重启完成前不要下发其他动作。`
      : `Restart the whole machine ${name}?\n\nThis writes the one-shot Node label rlark.io/restart-request: the robot's tuner stops the driver, powers off and reboots the machine once (only kubelet, without powering off, when the node profile is kubelet-restart-required), under its node-profile, occupancy (a Run or device session) and emergency-stop guards, so it may queue or refuse.\n\nMake sure someone is on site, the robot's surroundings are safe, and its emergency stop is reachable; send no other action until it finishes.`, zh ? "整机重启" : "Restart", zh)) return;
    restart.start({ key: keyOf(item), node: name, namespace: item.metadata.namespace, nodeUID: item.spec.nodeUID });
  };

  // Inventory rows: the quiet-list grammar for non-robot nodes — icon, name, a dot status word, mono facts and a
  // chevron; the open detail spans the full width below the row.
  const row = (item: StationItem) => {
    const key = keyOf(item);
    const facts = stationFacts(item, clusterForStation(clusters, item.metadata.namespace), now, zh);
    const phase = stationPhase(item);
    const admission = admissionOf(item);
    const identityOff = siteNodeOf(item)?.identity_verified === "False";
    const detailsID = `station-details-${item.metadata.namespace}-${item.metadata.name}`;
    return <div key={key} className={`station-inv${openKey === key ? " is-expanded" : ""}${phase === "Retired" ? " is-retired" : ""}`}>
      <div className="station-inv-row">
        {isHolderItem(item) ? <input type="checkbox" checked={chosen.has(selectionKey(item))} aria-label={`${zh ? "选择" : "Select"} ${item.metadata.name}`} onChange={(event) => choose(item, event.target.checked)} /> : <span className="station-inv-icon" aria-hidden="true"><Server size={15} /></span>}
        <div className="station-inv-name">
          <h3><NodeName node={nodeOf(item)} /></h3>
          <small>{identityOff ? <strong className="is-alert">{zh ? "身份不匹配" : "identity mismatch"}</strong> : null}{admission ? <span title={admission.reason}>{admissionStateLabel(admission.state, zh)}</span> : showAdmissions && !admissionsLoading ? <span>{zh ? "未用入网码" : "No code"}</span> : null} <code className="inline-code">UID {shortUID(item.spec.nodeUID)}</code></small>
          {holderSwitch(item)}
        </div>
        <span className={`station-inv-status status ${stationStatusClass(phase)}`}><i />{stationPhaseLabel(phase, zh)}</span>
        <dl className="station-inv-facts">{facts.slice(0, 3).map((fact) => <div key={fact.key}><dt>{fact.label}</dt><dd>{fact.value}</dd></div>)}</dl>
        <button id={`station-expand-${item.metadata.namespace}-${item.metadata.name}`} type="button" className="station-inv-expand" aria-expanded={openKey === key} aria-haspopup="dialog" aria-controls={detailsID} aria-label={openKey === key ? (zh ? "关闭详情" : "Close details") : (zh ? "展开详情" : "Expand details")} title={openKey === key ? (zh ? "关闭详情" : "Close details") : (zh ? "展开详情" : "Expand details")} onClick={() => toggleOpen(item)}>
          <ChevronDown size={16} className={openKey === key ? "is-open" : ""} aria-hidden="true" />
        </button>
      </div>
    </div>;
  };

  const cardHandlers = useRef({ powerPress, restartPress, recheck, toggleOpen, openZoom });
  cardHandlers.current = { powerPress, restartPress, recheck, toggleOpen, openZoom };
  const cardActions = useMemo(() => {
    type Actions = Pick<ComponentProps<typeof StationCard>, "onToggle" | "onChoose" | "onZoom"> & {
      press: ComponentProps<typeof StationCard>["power"]["press"];
      start: () => void;
      run: () => void;
    };
    return new Map(places.map((item): [string, Actions] => [keyOf(item), {
      press: (action, label) => cardHandlers.current.powerPress(item, action, label),
      start: () => void cardHandlers.current.restartPress(item),
      run: () => void cardHandlers.current.recheck(item),
      onToggle: () => cardHandlers.current.toggleOpen(item),
      onChoose: (checked) => choose(item, checked),
      onZoom: (camera, trigger) => cardHandlers.current.openZoom(item, camera, trigger),
    }]));
  }, [places, choose]);
  const card = (item: StationItem, variant: StationCardVariant) => {
    const key = keyOf(item);
    const labels = labelsOf(item);
    const actions = cardActions.get(key)!;
    // The card shows the assessed recovery path after a click; until then only the page's own recovery line is shown.
    const rejoinMessage = rejoinNotice[key];
    const rejoinTask = rejoinTasks[key];
    const rejoinPending = rejoinBusy(rejoinTask);
    const rejoinCard = rejoinTask ? rejoinObservation(rejoinTask, zh) : undefined;
    const observation = restartObservationOf(item);
    const outstanding = outstandingRestart(observation);
    const local = restart.requests[key];
    // The restart entry is for an S1U robot (its Addon's tuner is the one that acts on rlark.io/restart-request). The
    // button is offered only while the plane sees it Bound; the records and a request already in flight stay visible
    // when a reboot takes it Offline for a while, so the card does not forget what is happening. The write re-checks
    // the management Node's identity and reachability.
    const isS1U = !item.spec.retired && machineModel(labels).toLowerCase() === "s1u";
    const restartAvailable = stationPhase(item) === "Bound" && isS1U;
    const restartBlocked = !local && outstanding
      ? (zh
        ? `节点上已有未完成的重启请求 ${outstanding.request}（${restartPhaseLabel(outstanding.phase, zh)}）${outstanding.why ? `：${outstanding.why}` : ""}。等它结束后再提交新的请求。`
        : `The Node already carries an unfinished restart request ${outstanding.request} (${restartPhaseLabel(outstanding.phase, zh)})${outstanding.why ? `: ${outstanding.why}` : ""}. Wait for it to finish before asking again.`)
      : undefined;
    return <StationCard
      key={key}
      holderMachine={holderMachines[item.metadata.name]}
      station={item}
      cluster={clusterForStation(clusters, item.metadata.namespace)}
      node={nodeOf(item)}
      siteNode={siteNodeOf(item)}
      cameraReport={fleetByKey.get(key)?.annotations?.["rlark.io/cameras"]}
      admission={admissionOf(item)}
      labels={labels}
      powerNote={powerNoteOf(key)}
      siteDataState={publicInventory && fleetByKey.get(key)?.annotations?.["rlark.io/cameras"] ? "ready" : siteDataState}
      now={now}
      zh={zh}
      expanded={openKey === key}
      liveEnabled={cardLive}
      fps={fps}
      chosen={chosen.has(selectionKey(item))}
      power={{ pending: power.pending, press: actions.press, request: power.requests[key] }}
      restart={isS1U ? {
        available: restartAvailable,
        pending: restart.pending && (local ? local.phase === "sending" : restart.activeLabel === item.metadata.name),
        blocked: restartBlocked,
        request: local,
        outstanding: local ? undefined : outstanding,
        observation,
        start: actions.start,
      } : undefined}
      recheck={{ pending: recheckKey === key, run: actions.run }}
      rejoin={{
        liveKey: key,
        notice: rejoinMessage,
        pending: rejoinPending,
        task: rejoinCard,
        reason: zh
          ? "已入网的机器人按原 Machine 与 NodeClass 配置提交重接，不输入 SSH 口令。其他情况只说明原因并给出人工入口，不会新建记录。"
          : "A robot that already joined submits a rejoin with its Machine and NodeClass configuration, and no SSH password. Any other case only explains why and offers the manual entry. No record is created.",
        press: () => submitRobotRejoin(item, key),
        manual: () => manualRobotRejoin(item),
      }}
      variant={variant}
      onToggle={actions.onToggle}
      onChoose={actions.onChoose}
      onZoom={actions.onZoom}
    />;
  };

  const panel = (item: StationItem) => {
    const key = keyOf(item);
    return <StationDetailPanel
      key={`panel-${key}`}
      station={item}
      cluster={clusterForStation(clusters, item.metadata.namespace)}
      siteNode={siteNodeOf(item)}
      admission={admissionOf(item)}
      hasNode={key in nodesByKey}
      labels={labelsOf(item)}
      powerNote={powerNoteOf(key)}
      repairNote={nodesByKey[key]?.metadata.annotations?.["rlark.io/repair"]}
      siteDataState={siteDataState}
      refreshError={actionError?.key === key ? actionError.message : ""}
      now={now}
      zh={zh}
      power={{ press: (action, label) => powerPress(item, action, label) }}
      deleting={deletePending === key}
      admissionPending={admissionPending?.key === key ? admissionPending.kind : ""}
      onDismiss={() => closePanel(item)}
      cameraActive={!zoom}
      onDelete={() => void removeRecord(item)}
      onReissue={() => void actAdmission(item, "reissue")}
      onRevoke={() => void actAdmission(item, "revoke")}
      onRefresh={() => { setActionError(undefined); void load(); }}
      onZoom={(view, trigger) => openZoom(item, view, trigger)}
    />;
  };

  const kpis: { id: SummaryFilter; label: string; count: number }[] = [
    { id: "robots", label: zh ? "机器人总数" : "Robots", count: robotCount },
    { id: "allClear", label: zh ? "完全正常" : "All clear", count: [...metaByKey.values()].filter((meta) => meta.allClear).length },
    { id: "alerts", label: zh ? "需关注异常" : "Needs attention", count: metrics.alerts },
    { id: "driver", label: zh ? "驱动就绪" : "Drivers ready", count: metrics.driverReady },
    { id: "powered", label: zh ? "未启动驱动" : "Driver stopped", count: [...metaByKey.values()].filter((meta) => meta.powerBucket === "powered").length },
    { id: "off", label: zh ? "未上电" : "Off", count: [...metaByKey.values()].filter((meta) => meta.powerBucket === "off").length },
    { id: "home", label: zh ? "已回位" : "Home", count: [...metaByKey.values()].filter((meta) => meta.home).length },
    { id: "notHome", label: zh ? "未回位" : "Not home", count: [...metaByKey.values()].filter((meta) => meta.notHome).length },
    { id: "calling", label: zh ? "呼叫中" : "Calling", count: [...metaByKey.values()].filter((meta) => meta.calling).length },
    { id: "camera", label: zh ? "相机异常" : "Camera faults", count: metrics.cameraFault },
    { id: "occupied", label: zh ? "占用中" : "Occupied", count: metrics.occupied },
    { id: "free", label: zh ? "未占用" : "Free", count: [...metaByKey.values()].filter((meta) => meta.model && !meta.occupied).length },
    { id: "offline", label: zh ? "离线" : "Offline", count: metrics.byPhase.Offline ?? 0 },
    { id: "vendor", label: zh ? "归还厂商" : "With vendor", count: [...metaByKey.values()].filter((meta) => meta.vendorHeld).length },
  ];
  const modes: [FleetViewMode, string][] = [
    ["table", zh ? "列表" : "List"], ["cards", zh ? "卡片" : "Cards"], ["wall", zh ? "监控墙" : "Camera wall"],
  ];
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
    name: group.name, online: group.online, total: group.items.length, alerts: group.alerts,
    collapsed: collapsed.has(group.id), onToggle: () => toggleGroup(group.id), zh,
  });

  const overlays = <>
    {zoom && <CameraPreviewDialog node={zoom.item.metadata.name} namespace={zoom.item.metadata.namespace} view={zoom.view} cell={zoom.cell} zh={zh} fps={fps} onDismiss={closeZoom} />}
    {detailItem && <StationDetailDialog labelledBy={`${detailsID}-title`} onClose={() => closePanel(detailItem)}>
      {panel(detailItem)}
    </StationDetailDialog>}
    {heldRobots.length > 0 && (stopHost ? createPortal(stopAll, stopHost) : stopAll)}
    {!detailItem && !zoom && <BatchProgressPanel batch={power.batch} retryFailed={power.retryFailed} dismissBatch={() => { power.dismissBatch(); power.clear(); }} zh={zh} />}
    {(power.pending || power.message) && (!power.batch || detailItem || zoom) && (toastHost ? createPortal(powerToast, toastHost) : powerToast)}
    {(restart.pending || restart.message) && (toastHost ? createPortal(restartToast, toastHost) : restartToast)}
  </>;

  return (
    <StationsSharedView
      role="admin" overlays={overlays} zh={zh} copy={c}
      phase={phase} phaseTabs={phaseTabs} phaseCount={count} onPhase={setPhase}
      view={view} onView={changeView} modes={modes}
      cardPageSize={cardPageSize} onCardPageSize={(size) => { setCardPageSize(size); setCardPage(1); }}
      cardLive={cardLive} onCardLive={setCardLive} liveStreams={liveStreams} onLiveStreams={setLiveStreams} fps={fps} onFps={setFps}
      cardPage={currentCardPage} cardPages={cardPages} onCardPage={setCardPage}
      search={search} onSearch={setSearch} searchCount={visible.length}
      onRefresh={async () => {
        if (refreshing) return;
        setRefreshing(true);
        await load();
      }}
      refreshing={refreshing}
      clusters={orderedClusters} clusterID={clusterID} onCluster={setClusterID}
      toolbarExtras={<>
        <button type="button" className="secondary-button station-operation-history" onClick={() => setShowNodeOperations((value) => !value)} disabled={!clusterID} aria-expanded={showNodeOperations}>
          <ListFilter size={15} />{zh ? "节点操作" : "Node operations"}
        </button>
        <button type="button" className="secondary-button" onClick={onModels}>{zh ? "机器人型号" : "Robot models"}<Boxes size={14} /></button>
        <button type="button" className="primary-button station-join-code" onClick={() => onJoin()} disabled={!clusters.length}>
          <KeyRound size={15} />{zh ? "加入节点" : "Add node"}
        </button>
      </>}
      belowToolbar={showNodeOperations && clusterID && <NodeOperations key={clusterID} clusterID={clusterID} zh={zh} nodeAt={nodeAt} />}
      error={error}
      kpis={kpis} summaryFilter={summaryFilter} onSummaryFilter={(id) => setSummaryFilter(id === summaryFilter ? "" : id)}
      alertOnly={alertOnly} onAlertOnly={setAlertOnly}
      models={models} model={model} onModel={setModel} zones={zones} zone={zone} onZone={setZone}
      powerFilter={powerFilter} onPowerFilter={setPowerFilter} occupancy={occupancy} onOccupancy={setOccupancy} sort={sort} onSort={setSort}
      wallControls={view === "wall" && <div className="stations-wall-controls">
        {wallKeys.size > 0 && <button type="button" className="secondary-button" onClick={() => { setWallKeys(new Set()); setWallPage(1); }}>
          {zh ? "显示全部机器人" : "Show all robots"}
        </button>}
        <FleetPagination page={currentWallPage} pageCount={wallPages} zh={zh} onPage={setWallPage} />
      </div>}
      selection={view !== "wall" && <>
        <div className="stations-selection">
          <RobotHolderBar nodes={holderItems.map(holderNode)} chosen={new Set(holderItems.filter((item) => chosen.has(selectionKey(item))).map(keyOf))} zh={zh}
            onChoose={(keys, on) => holderItems.filter((item) => keys.includes(keyOf(item))).forEach((item) => choose(item, on))} />
          {entries.length > 0 && <button type="button" className="secondary-button" disabled={chosenEntries.length === entries.length} onClick={() => {
            setChosen((current) => new Set([...current, ...visibleRobots.map(selectionKey)]));
          }}>{zh ? `选中筛选出的 ${entries.length} 台` : `Select ${entries.length} matching`}</button>}
          {entries.length > 0 && <>
            <button type="button" className="secondary-button" disabled={!chosen.size} onClick={() => setChosen(new Set())}>{zh ? "清空选择" : "Clear selection"}</button>
            <button type="button" className="secondary-button" disabled={!chosenEntries.length} onClick={() => {
              setWallKeys((current) => new Set([...current, ...chosenItems.map(selectionKey)]));
              changeView("wall");
            }}>{zh ? "加入监控墙" : "Add to camera wall"}</button>
            <RobotControls robots={entries} chosen={chosenEntries} power={power} zh={zh} showMessage={false} showCount={entries.length !== holderItems.length} showStop={false} showHome={false} />
            <button type="button" className={poseDesiredHome ? "primary-button" : "secondary-button"} aria-pressed={poseDesiredHome} disabled={poseDesiredPending || !chosenEntries.length}
              title={zh ? `把选中的机器人设为期望回位：空闲且驱动在跑时自动回位，没到位会重试；外部控制或 Run 接手后退出，再按一次恢复（Run 占用中时打断它回位一次）。点亮时再点取消。${homeCaution(zh)}` : `Want the chosen robots home: each homes by itself whenever idle and ready, and tries again until there; external control or a Run takes it out, a press takes it back (interrupting a Run to home it once). Press again while lit to allow any pose. ${homeCaution(zh)}`}
              onClick={() => void toggleDesiredPose()}>
              <House size={14} />{poseDesiredHome ? (zh ? `期望回位中（${chosenEntries.length} 台）` : `Wanted home (${chosenEntries.length})`) : (zh ? `期望回位（${chosenEntries.length} 台）` : `Want home (${chosenEntries.length})`)}
            </button>
            {notHome.length > 0 && <small className="stations-not-home" role="status" title={notHome.join("\n")}>{zh ? `未回位 ${notHome.length} 台` : `${notHome.length} not home`}</small>}
          </>}
          <button type="button" className={callsMuted ? "primary-button" : "secondary-button"} aria-pressed={callsMuted} disabled={muting || !heldRobots.length}
            title={zh ? "期望状态：点亮后所有机器人的呼叫只亮红灯不播报，再点一次恢复红灯+播报（无需选中）" : "Desired mute: when lit, all robot calls show red lamp without voice; press again to restore voice (no selection needed)"}
            onClick={() => void muteCalls()}>
            {callsMuted ? (zh ? "呼叫已静音" : "Calls muted") : (zh ? "呼叫静音" : "Mute calls")}
          </button>
        </div>
        {view === "table" && groups.size > 0 && <div className="stations-table-clusters" role="group" aria-label={zh ? "折叠集群" : "Collapse clusters"}>
          {[...groups.values()].map((group) => <StationGroupToggle key={group.id} {...groupProps(group)} />)}
        </div>}
      </>}
    >
      <section className={`stations-groups refreshable-region${refreshing ? " is-refreshing" : ""}`} aria-busy={refreshing} aria-label={zh ? "场站节点" : "Site nodes"}>
        {loading && items.length === 0 ? <div className="stations-state muted">{zh ? "正在加载…" : "Loading…"}</div>
          : view === "wall" ? <CameraWallView items={wallItems} metaByKey={metaByKey} zh={zh} fps={fps} page={currentWallPage} onPreview={openZoom} />
          : visible.length === 0 ? <div className="stations-state muted">{zh ? "没有匹配的场站节点" : "No matching site nodes"}</div>
          : view === "table" ? <StationsTableView items={unfolded} metaByKey={metaByKey} nodesByKey={nodesByKey} chosen={new Set(visible.filter((item) => (isRobotItem(item) || isHolderItem(item)) && chosen.has(selectionKey(item))).map(keyOf))} holder={holderSwitch}
              now={now} zh={zh} restartBusy={(item) => Boolean(outstandingRestart(restartObservationOf(item)) ||
                (restart.pending && restart.activeLabel === item.metadata.name))}
              recheckKey={recheckKey} onChoose={choose} onPower={powerPress} onDetails={toggleOpen} onRecheck={(item) => void recheck(item)}
              onRejoin={(item) => submitRobotRejoin(item, keyOf(item))} onPreview={(item, trigger) => {
                const cells = stationCameraCells(item, zh);
                const primary = cells.find((cell) => cell.frames && cell.present !== false) ?? cells.find((cell) => cell.present !== false) ?? cells[0];
                if (primary) openZoom(item, primary.view, trigger);
              }} />
          : [...groups.values()].map((group) => {
            const pageItems = group.items.filter((item) => cardKeys.has(keyOf(item)));
            const isCollapsed = collapsed.has(group.id);
            if (!isCollapsed && !pageItems.length) return null;
            const controls = pageItems.filter((item) => isControlPlaneLabels(labelsOf(item)));
            const robots = pageItems.filter((item) => isRobotPlace(item) && !isControlPlaneLabels(labelsOf(item)));
            const others = pageItems.filter((item) => !isControlPlaneLabels(labelsOf(item)) && !isRobotPlace(item));
            return <StationGroup key={group.id} {...groupProps(group)}>
              {controls.map((item) => card(item, "control"))}
              {robots.length > 0 && <CardGrid items={robots} className="is-robot-grid" renderCard={(item) => card(item, "robot")} />}
              {others.length > 0 && <div className="stations-inv-list">{others.map(row)}</div>}
            </StationGroup>;
          })}
        <RefreshOverlay visible={refreshing} label={zh ? "刷新中" : "Refreshing"} />
      </section>

      <section className="stations-admission-section" aria-labelledby="stations-admissions-title">
        <header className="stations-admission-section-heading">
          <button type="button" id="stations-admissions-title" className="stations-group-toggle" aria-expanded={showAdmissions} onClick={() => setShowAdmissions(!showAdmissions)}>
            <ChevronDown size={14} aria-hidden="true" /><strong>{zh ? "入网记录" : "Admission records"}</strong>
          </button>
          {showAdmissions && <span className="stations-table-count">{recordAdmissions.length} {zh ? "条记录" : "records"}</span>}
        </header>
        {showAdmissions && (admissionsLoading ? <div className="stations-state muted">{zh ? "正在加载入网记录…" : "Loading admission records…"}</div>
          : <AdmissionRecords admissions={recordAdmissions} clusters={clusters} loadError={admissionError} zh={zh} onJoin={onJoin} onChanged={() => load()} />)}
      </section>
    </StationsSharedView>
  );
}
