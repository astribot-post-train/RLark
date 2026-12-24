import { useCallback, useEffect, useRef, useState } from "react";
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

async function listStations(clusterID: string, publicInventory: boolean, signal: AbortSignal) {
  const result: StationItem[] = [];
  let next: string | undefined;
  do {
    // The sorted inventory has the Node labels and camera metadata in each station.
    const page = await stationsApi.list(
      {
        sort: publicInventory ? "name" : undefined,
        cluster_id: clusterID || undefined,
        limit: "200",
        continue: next,
      },
      signal,
    );
    result.push(...page.items);
    next = page.continue || undefined;
  } while (next);
  return result;
}

async function readManagedStations(clusterID: string, signal: AbortSignal) {
  const [records, clusters, nodes] = await Promise.all([
    listStations(clusterID, false, signal),
    clustersApi.list<ClusterSummary>(),
    nodesApi.list(),
  ]);
  return { records, clusters, nodesByKey: indexNodes(nodes) };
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

// One read of the page at a time: a new one, or cancel, drops the one that runs.
function useLatestLoad(
  read: (signal: AbortSignal) => Promise<void>,
  errorText: (reason: Error) => string,
) {
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const activeRequest = useRef<AbortController | null>(null);
  const cancel = useCallback(() => activeRequest.current?.abort(), []);

  const load = async () => {
    setLoading(true);
    setError("");
    cancel();
    const controller = new AbortController();
    const { signal } = controller;
    activeRequest.current = controller;
    try {
      await read(signal);
    } catch (reason) {
      if (!signal.aborted) setError(errorText(reason as Error));
    } finally {
      if (!signal.aborted) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  };
  return { status: { loading, refreshing, setRefreshing, error }, load, cancel };
}

const publicErrorText = (reason: Error, zh: boolean) =>
  reason instanceof ApiError
    ? bilingual(zh)(
        `场站列表加载失败（HTTP ${reason.status}）`,
        `Station list failed to load (HTTP ${reason.status})`,
      )
    : reason.message;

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

  const loadSummary = async (signal: AbortSignal) => {
    const summary = await stationsApi.summary(clusterID || undefined, signal).catch(() => undefined);
    if (!signal.aborted) setServerSummary(summary);
  };

  const loadPublicInventory = async (signal: AbortSignal) => {
    const records = await listStations(clusterID, true, signal);
    if (signal.aborted) return;
    setItems(records);
    setSiteDataState("unavailable");
  };

  const loadManagedStations = async (signal: AbortSignal) => {
    void loadSummary(signal);
    const latest = await readManagedStations(clusterID, signal);
    if (signal.aborted) return;
    setClusters(latest.clusters);
    nodes.updateNodes(() => latest.nodesByKey);
    setItems(latest.records);
    void loadSiteNodes(latest.clusters, signal);
  };

  const { status, load, cancel } = useLatestLoad(
    (signal) => (publicInventory ? loadPublicInventory(signal) : loadManagedStations(signal)),
    (reason) => (publicInventory ? publicErrorText(reason, zh) : reason.message),
  );
  useEffect(() => {
    setServerSummary(undefined);
    return cancel;
  }, [clusterID, cancel]);
  // What waits minutes before it reloads (a restart) still reads the cluster chosen by then.
  const { refresh } = useAutoRefresh(load, 30000, [clusterID]);

  return { items, clusters, ...nodes, serverSummary, ...site, ...status, now, load: refresh };
}
