import { useCallback, useEffect, useState } from "react";
import { ApiError } from "../../api";
import { clustersApi, nodesApi } from "../../backend";
import { useAutoRefresh } from "../../hooks";
import type { ClusterSummary, CRDNode } from "../../types";
import { stationsApi, type StationItem, type StationSummary } from "../api";
import { useLatestRead } from "../components/useAbortableRead";
import { useNodeEvents } from "../components/useNodeEvents";
import { bilingual } from "../i18n";
import { listAllStations } from "../lib/listAllStations";
import { RepeatedCursorError } from "../lib/readAllPages";
import { indexNodes } from "../lib/stationKeys";
import { useSiteNodes } from "./useSiteNodes";

// The time the ages on the page are counted to: it moves by itself and with every new list.
function useListClock(items: StationItem[]) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 15000);
    return () => window.clearInterval(timer);
  }, []);
  useEffect(() => setNow(Date.now()), [items]);
  return now;
}

type NodesByKey = Record<string, CRDNode>;
export type UpdateNodes = (update: (current: NodesByKey) => NodesByKey) => void;

// The Nodes by keyOf their stations, for the display names, labels and annotations of the site nodes.
function useNodesByKey(publicInventory: boolean) {
  // A robot keeps its name while its Node is away (it changes hands): lastSeen has every Node read so far.
  const [{ nodesByKey, lastSeen }, setNodes] = useState<Record<"nodesByKey" | "lastSeen", NodesByKey>>({
    nodesByKey: {},
    lastSeen: {},
  });
  const updateNodes = useCallback<UpdateNodes>(
    (update) =>
      setNodes((current) => {
        const latest = update(current.nodesByKey);
        return { nodesByKey: latest, lastSeen: { ...current.lastSeen, ...latest } };
      }),
    [],
  );
  useNodeEvents(
    (nodes, gone) =>
      updateNodes((current) => {
        const next = { ...current, ...indexNodes(nodes) };
        for (const key of gone) delete next[key];
        return next;
      }),
    !publicInventory,
  );

  const nodeAt = (namespace: string, name: string) =>
    lastSeen[`${namespace}/${name}`] ?? { metadata: { name } };
  const nodeOf = (item: StationItem) =>
    publicInventory
      ? { metadata: item.metadata }
      : nodeAt(item.metadata.namespace, item.metadata.name);

  return { nodesByKey, updateNodes, nodeAt, nodeOf };
}

function readErrorText(reason: unknown, publicInventory: boolean, zh: boolean) {
  const t = bilingual(zh);
  if (reason instanceof RepeatedCursorError) return t("场站分页游标重复", "Repeated station page cursor");
  if (publicInventory && reason instanceof ApiError) {
    return t(`场站列表加载失败（HTTP ${reason.status}）`, `Station list failed to load (HTTP ${reason.status})`);
  }
  return (reason as Error).message;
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
  const [items, setItems] = useState<StationItem[]>([]);
  const [clusters, setClusters] = useState<ClusterSummary[]>([]);
  const nodes = useNodesByKey(publicInventory);
  const [serverSummary, setServerSummary] = useState<StationSummary>();
  const { loadSiteNodes, setSiteDataState, ...site } = useSiteNodes(clusters, clusterID);
  const now = useListClock(items);

  // The sorted inventory includes Node labels and camera metadata in each station.
  const listStations = (signal: AbortSignal) =>
    listAllStations({ sort: publicInventory ? "name" : undefined, cluster_id: clusterID || undefined }, signal);

  const loadSummary = async (signal: AbortSignal) => {
    const summary = await stationsApi.summary(clusterID || undefined, signal).catch(() => undefined);
    if (!signal.aborted) setServerSummary(summary);
  };

  const loadPublicInventory = async (signal: AbortSignal) => {
    const records = await listStations(signal);
    if (signal.aborted) return;
    setItems(records);
    setSiteDataState("unavailable");
  };

  const loadManagedStations = async (signal: AbortSignal) => {
    void loadSummary(signal);
    const [records, latestClusters, latestNodes] = await Promise.all([
      listStations(signal),
      clustersApi.list<ClusterSummary>(),
      nodesApi.list(),
    ]);
    if (signal.aborted) return;
    setClusters(latestClusters);
    nodes.updateNodes(() => indexNodes(latestNodes));
    setItems(records);
    void loadSiteNodes(latestClusters, signal);
  };

  // Set by the page's refresh button, until the read it asked for is over.
  const [refreshing, setRefreshing] = useState(false);
  const { loading, error, load, cancel } = useLatestRead(
    async (signal) => {
      try {
        await (publicInventory ? loadPublicInventory(signal) : loadManagedStations(signal));
      } finally {
        if (!signal.aborted) setRefreshing(false);
      }
    },
    { errorText: (reason) => readErrorText(reason, publicInventory, zh) },
  );
  useEffect(() => {
    setServerSummary(undefined);
    return cancel;
  }, [clusterID, cancel]);
  // What waits minutes before it reloads (a restart) still reads the cluster chosen by then.
  const { refresh } = useAutoRefresh(load, 30000, [clusterID]);

  return {
    items, clusters, ...nodes, serverSummary, ...site, loading, refreshing, setRefreshing, error, now, load: refresh,
  };
}
