import { useEffect, useRef, useState } from "react";
import { ApiError } from "../../api";
import { clustersApi, nodesApi } from "../../backend";
import { useAutoRefresh } from "../../hooks";
import type { ClusterSummary, CRDNode } from "../../types";
import { stationsApi, type StationItem, type StationSummary } from "../api";
import { useNodeEvents } from "../components/useNodeEvents";
import { bilingual } from "../i18n";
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

async function readStations(
  {
    clusterID,
    publicInventory,
    zh,
  }: { clusterID: string; publicInventory: boolean; zh: boolean },
  signal: AbortSignal,
) {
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
      throw new Error(bilingual(zh)("场站分页游标重复", "Repeated station page cursor"));
    }
    if (next) tokens.add(next);
  } while (next);
  return result;
}

// The Nodes by keyOf their stations, for the display names, labels and annotations of the site nodes.
function useNodesByKey(publicInventory: boolean) {
  const [nodesByKey, setNodesByKey] = useState<Record<string, CRDNode>>({});
  useNodeEvents(
    (nodes, gone) =>
      setNodesByKey((current) => {
        const next = { ...current, ...indexNodes(nodes) };
        for (const key of gone) delete next[key];
        return next;
      }),
    !publicInventory,
  );

  // A robot keeps its name while its Node is away (it changes hands).
  const lastNodes = useRef<Record<string, CRDNode>>({});
  Object.assign(lastNodes.current, nodesByKey);
  const nodeAt = (namespace: string, name: string) =>
    lastNodes.current[`${namespace}/${name}`] ?? { metadata: { name } };
  const nodeOf = (item: StationItem) =>
    publicInventory
      ? { metadata: item.metadata }
      : nodeAt(item.metadata.namespace, item.metadata.name);

  return { nodesByKey, setNodesByKey, nodeAt, nodeOf };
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
  const nodes = useNodesByKey(publicInventory);
  const [serverSummary, setServerSummary] = useState<StationSummary>();
  const { loadSiteNodes, setSiteDataState, ...site } = useSiteNodes(clusters, clusterID);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const now = useListClock(items);
  const activeRequest = useRef<AbortController | null>(null);

  const loadSummary = async (signal: AbortSignal) => {
    const summary = await stationsApi.summary(clusterID || undefined, signal).catch(() => undefined);
    if (!signal.aborted) setServerSummary(summary);
  };

  const loadPublicInventory = async (signal: AbortSignal) => {
    const records = await readStations({ clusterID, publicInventory, zh }, signal);
    if (signal.aborted) return;
    setItems(records);
    setSiteDataState("unavailable");
  };

  const loadManagedStations = async (signal: AbortSignal) => {
    void loadSummary(signal);
    const [records, latestClusters, latestNodes] = await Promise.all([
      readStations({ clusterID, publicInventory, zh }, signal),
      clustersApi.list<ClusterSummary>(),
      nodesApi.list(),
    ]);
    if (signal.aborted) return;
    setClusters(latestClusters);
    nodes.setNodesByKey(indexNodes(latestNodes));
    setItems(records);
    void loadSiteNodes(latestClusters, signal);
  };

  const loadErrorText = (reason: Error) =>
    publicInventory && reason instanceof ApiError
      ? t(
          `场站列表加载失败（HTTP ${reason.status}）`,
          `Station list failed to load (HTTP ${reason.status})`,
        )
      : reason.message;

  const load = async () => {
    setLoading(true);
    setError("");
    activeRequest.current?.abort();
    const controller = new AbortController();
    const { signal } = controller;
    activeRequest.current = controller;
    try {
      await (publicInventory ? loadPublicInventory(signal) : loadManagedStations(signal));
    } catch (reason) {
      if (!signal.aborted) setError(loadErrorText(reason as Error));
    } finally {
      if (!signal.aborted) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  };

  useEffect(() => {
    setServerSummary(undefined);
    return () => activeRequest.current?.abort();
  }, [clusterID]);
  // What waits minutes before it reloads (a restart) still reads the cluster chosen by then.
  const { refresh } = useAutoRefresh(load, 30000, [clusterID]);

  return {
    items,
    clusters,
    ...nodes,
    serverSummary,
    ...site,
    loading,
    refreshing,
    setRefreshing,
    error,
    now,
    load: refresh,
  };
}
