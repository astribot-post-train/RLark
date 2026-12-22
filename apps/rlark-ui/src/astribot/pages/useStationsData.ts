import { useEffect, useMemo, useRef, useState } from "react";
import { ApiError } from "../../api";
import { clustersApi, nodesApi } from "../../backend";
import { useAutoRefresh } from "../../hooks";
import type { ClusterSummary, CRDNode } from "../../types";
import {
  nodeAdmissionsApi,
  siteNodesApi,
  stationsApi,
  type StationItem,
  type StationSummary,
} from "../api";
import { confirmInPage } from "../components/ConfirmDialog";
import { homeCaution } from "../components/RobotControls";
import { useNodeEvents } from "../components/useNodeEvents";
import { bilingual } from "../i18n";
import { desiredPoseView, robotPoseDesired } from "../lib/robotPose";
import type { NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import type { StationFleetMeta, StationSummaryMetrics } from "../lib/stationFleet";
import type { SummaryFilter } from "./StationsSharedView";

export interface FleetRobotEntry {
  key: string;
  node: string;
  namespace: string;
  labels?: Record<string, string>;
  powerNote?: string;
}

export function indexNodes(nodes: CRDNode[]) {
  return Object.fromEntries(
    nodes.map((node) => [`${node.metadata.namespace}/${node.metadata.name}`, node]),
  );
}

export function keyOf(item: StationItem) {
  return `${item.metadata.namespace}/${item.metadata.name}`;
}

export function selectionKey(item: StationItem) {
  return `${keyOf(item)}/${item.spec.nodeUID}`;
}

export function useStationsData({
  clusterID,
  publicInventory,
  zh,
}: {
  clusterID: string;
  publicInventory: boolean;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const [items, setItems] = useState<StationItem[]>([]);
  const [clusters, setClusters] = useState<ClusterSummary[]>([]);
  // The Nodes by "<namespace>/<name>", for the display names of the site nodes.
  const [nodesByKey, setNodesByKey] = useState<Record<string, CRDNode>>({});
  const [serverSummary, setServerSummary] = useState<StationSummary>();
  const [siteNodes, setSiteNodes] = useState<Record<string, SiteNode>>({});
  const [siteDataState, setSiteDataState] = useState<"loading" | "ready" | "unavailable">("loading");
  // The clusters whose site nodes could not be read last time: they keep the nodes read before.
  const [unreadClusters, setUnreadClusters] = useState<string[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const [now, setNow] = useState(() => Date.now());
  const activeRequest = useRef<AbortController | null>(null);

  const loadSiteData = async (latestClusters: ClusterSummary[], signal: AbortSignal) => {
    setSiteDataState((current) => (current === "ready" ? current : "loading"));
    const targets = latestClusters.filter(
      (cluster) => (!clusterID || cluster.id === clusterID) && !cluster.agentNamespaceConflict,
    );
    const results = await Promise.allSettled(
      targets.map((cluster) => siteNodesApi.list(cluster.id, signal)),
    );
    if (signal.aborted) return;
    const unread = targets
      .filter((_, index) => results[index].status === "rejected")
      .map((cluster) => cluster.id);
    const read = results.flatMap((result) =>
      result.status === "fulfilled" ? result.value.items : [],
    );
    setSiteNodes((current) =>
      Object.fromEntries(
        [
          ...Object.values(current).filter((node) => unread.includes(node.cluster_id)),
          ...read,
        ].map((node) => [`${node.cluster_id}/${node.node_name}`, node]),
      ),
    );
    setUnreadClusters(unread);
    setSiteDataState("ready");
  };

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
        const response = await stationsApi.list(
          {
            sort: publicInventory ? "name" : undefined,
            cluster_id: clusterID || undefined,
            limit: "200",
            continue: next,
          },
          signal,
        );
        result.push(...response.items);
        next = response.continue || undefined;
        if (next && tokens.has(next)) {
          throw new Error(t("场站分页游标重复", "Repeated station page cursor"));
        }
        if (next) tokens.add(next);
      } while (next);
      return result;
    };

    if (!publicInventory) {
      void stationsApi
        .summary(clusterID || undefined, signal)
        .then((result) => {
          if (!signal.aborted) setServerSummary(result);
        })
        .catch(() => {
          if (!signal.aborted) setServerSummary(undefined);
        });
    }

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
        loadStations(),
        clustersApi.list<ClusterSummary>(),
        nodesApi.list(),
      ]);
      if (signal.aborted) return;
      setClusters(latestClusters);
      setNodesByKey(indexNodes(nodes));
      setItems(records);
      void loadSiteData(latestClusters, signal);
    } catch (reason) {
      if (!signal.aborted) {
        setError(
          publicInventory && reason instanceof ApiError
            ? t(
                `场站列表加载失败（HTTP ${reason.status}）`,
                `Station list failed to load (HTTP ${reason.status})`,
              )
            : (reason as Error).message,
        );
      }
    } finally {
      if (!signal.aborted) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  };

  useEffect(() => {
    setServerSummary(undefined);
    void load();
    return () => activeRequest.current?.abort();
    // Cluster changes replace the snapshot.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [clusterID]);
  useAutoRefresh(() => load(), 30000);
  useNodeEvents(
    (nodes, gone) =>
      setNodesByKey((current) => {
        const next = { ...current, ...indexNodes(nodes) };
        for (const key of gone) delete next[key];
        return next;
      }),
    !publicInventory,
  );
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 15000);
    return () => window.clearInterval(timer);
  }, []);
  useEffect(() => setNow(Date.now()), [items]);

  // A robot keeps its name while its Node is away (it changes hands).
  const lastNodes = useRef<Record<string, CRDNode>>({});
  Object.assign(lastNodes.current, nodesByKey);
  const nodeAt = (namespace: string, name: string) =>
    lastNodes.current[`${namespace}/${name}`] ?? { metadata: { name } };
  const nodeOf = (item: StationItem) =>
    publicInventory
      ? { metadata: item.metadata }
      : nodeAt(item.metadata.namespace, item.metadata.name);
  const siteNodeOf = (item: StationItem) =>
    siteNodes[
      `${clusterForStation(clusters, item.metadata.namespace)?.id}/${item.metadata.name}`
    ];

  // Of the station's own cluster: one that cannot be read says nothing about the others.
  const siteDataStateOf = (item: StationItem) =>
    unreadClusters.includes(clusterForStation(clusters, item.metadata.namespace)?.id ?? "")
      ? "unavailable"
      : siteDataState;

  return {
    items,
    clusters,
    nodesByKey,
    setNodesByKey,
    serverSummary,
    siteNodes,
    siteDataState,
    siteDataStateOf,
    loading,
    refreshing,
    setRefreshing,
    error,
    now,
    load,
    nodeAt,
    nodeOf,
    siteNodeOf,
  };
}

export function useStationAdmissions({
  clusters,
  clusterID,
  admissionsScope,
}: {
  clusters: ClusterSummary[];
  clusterID: string;
  admissionsScope: string;
}) {
  const [admissions, setAdmissions] = useState<NodeAdmission[]>([]);
  const [admissionsLoading, setAdmissionsLoading] = useState(false);
  const [admissionError, setAdmissionError] = useState("");

  useEffect(() => {
    if (!admissionsScope) {
      setAdmissionsLoading(false);
      return;
    }
    const controller = new AbortController();
    const { signal } = controller;
    const targets = clusters.filter(
      (cluster) =>
        !cluster.agentNamespaceConflict &&
        (admissionsScope === "*"
          ? !clusterID || cluster.id === clusterID
          : cluster.id === admissionsScope),
    );
    setAdmissionsLoading(true);
    setAdmissionError("");
    void Promise.allSettled(
      targets.map((cluster) => nodeAdmissionsApi.list(cluster.id, signal)),
    ).then((results) => {
      if (signal.aborted) return;
      const fresh: NodeAdmission[] = [];
      let failure = "";
      const refreshed = new Set<string>();
      results.forEach((result, index) => {
        if (result.status === "fulfilled") {
          refreshed.add(targets[index].id);
          fresh.push(...result.value.items);
        } else {
          failure = (result.reason as Error).message;
        }
      });
      setAdmissions((current) => [
        ...current.filter((entry) => !refreshed.has(entry.cluster_id)),
        ...fresh,
      ]);
      setAdmissionError(failure);
      setAdmissionsLoading(false);
    });
    return () => controller.abort();
  }, [admissionsScope, clusterID, clusters]);

  const admissionsByKey = useMemo(
    () =>
      new Map(admissions.map((entry) => [`${entry.cluster_id}/${entry.node_name}`, entry])),
    [admissions],
  );

  return { admissions, admissionsLoading, admissionError, admissionsByKey };
}

export function useRobotFleetToggles({
  heldRobots,
  chosenEntries,
  nodesByKey,
  zh,
  load,
}: {
  heldRobots: FleetRobotEntry[];
  chosenEntries: FleetRobotEntry[];
  nodesByKey: Record<string, CRDNode>;
  zh: boolean;
  load: () => Promise<void>;
}) {
  const t = bilingual(zh);
  // The robots that refused, until the next press or a manual refresh; load() has its own error.
  const [error, setError] = useState("");
  const [muting, setMuting] = useState(false);
  const [muteOverride, setMuteOverride] = useState<boolean>();
  const [poseDesiredPending, setPoseDesiredPending] = useState(false);
  const [poseDesiredOverride, setPoseDesiredOverride] = useState<boolean>();

  // Declarative desired call mute (rlark.io/robot-call-mute): applies to every held robot without selection.
  const serverMuted =
    heldRobots.length > 0 &&
    heldRobots.every(
      (robot) =>
        (nodesByKey[robot.key]?.metadata?.labels ?? robot.labels)?.["rlark.io/robot-call-mute"] ===
        "true",
    );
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
    setError("");
    setOverride(nextValue);
    const results = await Promise.allSettled(robots.map(write));
    const failed = results.flatMap((result, index) =>
      result.status === "rejected"
        ? [`${robots[index].node}: ${(result.reason as Error).message}`]
        : [],
    );
    setPending(false);
    void load();
    if (failed.length) {
      setOverride(undefined);
      setError(failed.join(t("；", "; ")));
    }
  };

  const muteCalls = () =>
    applyToRobots(
      heldRobots,
      !callsMuted,
      (robot) => stationsApi.setRobotCallMute(robot.node, robot.namespace, !callsMuted),
      setMuting,
      setMuteOverride,
    );

  // Declarative desired pose (rlark.io/robot-pose=home.<when>) for the chosen robots.
  const serverPoseHome =
    chosenEntries.length > 0 &&
    chosenEntries.every((robot) => {
      const labels = nodesByKey[robot.key]?.metadata?.labels ?? robot.labels;
      return robotPoseDesired(labels) === "home" && labels?.["rlark.io/pose-state"] !== "released";
    });
  const notHome = chosenEntries.flatMap((robot) => {
    const metadata = nodesByKey[robot.key]?.metadata;
    const view = desiredPoseView(
      metadata?.labels ?? robot.labels,
      metadata?.annotations?.["rlark.io/power"] ?? robot.powerNote,
      zh,
    );
    return view && !view.home ? [`${robot.node}：${view.text}`] : [];
  });
  useEffect(() => {
    if (poseDesiredOverride !== undefined && serverPoseHome === poseDesiredOverride) {
      setPoseDesiredOverride(undefined);
    }
  }, [poseDesiredOverride, serverPoseHome]);
  const poseDesiredHome = poseDesiredOverride ?? serverPoseHome;

  const toggleDesiredPose = async () => {
    const nextHome = !poseDesiredHome;
    const label = t(
      `期望回位：${chosenEntries.length} 台`,
      `Want home: ${chosenEntries.length} robots`,
    );
    const names = chosenEntries.map((robot) => robot.node).join(t("、", ", "));
    const hint = t(
      "它们空闲时会自己回位，直到取消。",
      "They home by themselves whenever idle until this is turned off.",
    );
    if (
      nextHome &&
      !(await confirmInPage(`${label}\n\n${names}\n${hint}${homeCaution(zh)}`, label, zh, true))
    ) {
      return;
    }
    await applyToRobots(
      chosenEntries,
      nextHome,
      (robot) => stationsApi.setRobotPose(robot.node, robot.namespace, nextHome ? "home" : ""),
      setPoseDesiredPending,
      setPoseDesiredOverride,
    );
  };

  return {
    error,
    setError,
    muting,
    callsMuted,
    muteCalls,
    poseDesiredPending,
    poseDesiredHome,
    notHome,
    toggleDesiredPose,
  };
}

export function buildStationKpis(
  metaByKey: Map<string, StationFleetMeta>,
  metrics: StationSummaryMetrics,
  robotCount: number,
  zh: boolean,
): { id: SummaryFilter; label: string; count: number }[] {
  const t = bilingual(zh);
  const counts = {
    allClear: 0,
    powered: 0,
    off: 0,
    home: 0,
    notHome: 0,
    calling: 0,
    free: 0,
    vendorHeld: 0,
  };
  for (const meta of metaByKey.values()) {
    if (meta.allClear) counts.allClear++;
    if (meta.powerBucket === "powered") counts.powered++;
    if (meta.powerBucket === "off") counts.off++;
    if (meta.home) counts.home++;
    if (meta.notHome) counts.notHome++;
    if (meta.calling) counts.calling++;
    if (meta.model && !meta.occupied) counts.free++;
    if (meta.vendorHeld) counts.vendorHeld++;
  }
  return [
    { id: "robots", label: t("机器人总数", "Robots"), count: robotCount },
    { id: "allClear", label: t("完全正常", "All clear"), count: counts.allClear },
    { id: "alerts", label: t("需关注异常", "Needs attention"), count: metrics.alerts },
    { id: "driver", label: t("驱动就绪", "Drivers ready"), count: metrics.driverReady },
    { id: "powered", label: t("未启动驱动", "Driver stopped"), count: counts.powered },
    { id: "off", label: t("未上电", "Off"), count: counts.off },
    { id: "home", label: t("已回位", "Home"), count: counts.home },
    { id: "notHome", label: t("未回位", "Not home"), count: counts.notHome },
    { id: "calling", label: t("呼叫中", "Calling"), count: counts.calling },
    { id: "camera", label: t("相机异常", "Camera faults"), count: metrics.cameraFault },
    { id: "occupied", label: t("占用中", "Occupied"), count: metrics.occupied },
    { id: "free", label: t("未占用", "Free"), count: counts.free },
    { id: "offline", label: t("离线", "Offline"), count: metrics.byPhase.Offline ?? 0 },
    { id: "vendor", label: t("归还厂商", "With vendor"), count: counts.vendorHeld },
  ];
}
