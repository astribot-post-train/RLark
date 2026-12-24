import { useCallback, useEffect, useRef, useState, type MutableRefObject } from "react";
import { stationsApi, type NodeOperation } from "../api";
import { bilingual } from "../i18n";
import {
  latestRemovalOperation, removalAppliesToNode, removalFailureMessage, removalIsActive, removalNextPollDelayMs,
  removalOperationKey, removalOutcome,
} from "../lib/nodeRemoval";
import { listNodeOperations } from "../lib/nodeOperation";
import { randomUUID } from "../lib/randomUUID";
import { addDismissed, entryKey, entryOutcome, persistRemovals, readDismissed, readStoredRemovals } from "./removalEntries";
import type { RemovalEntry, RemovalNotification } from "./removalProgressContext";

const withoutKey = (entries: RemovalEntry[], key: string) => entries.filter((entry) => entryKey(entry) !== key);

// Reads each cluster's operations: every 3 s while one of its removals is unfinished, less often after failed reads, and
// otherwise every 30 s, for the removals started elsewhere.
function useRemovalPoller(
  clusterIDs: string[],
  entriesRef: MutableRefObject<RemovalEntry[]>,
  mergeList: (clusterID: string, operations: NodeOperation[]) => void,
  nodeRevision: number,
  pollRevision: number,
) {
  const failedPolls = useRef<Record<string, number>>({});
  useEffect(() => {
    const controller = new AbortController();
    const timers = new Map<string, number>();
    const poll = async (clusterID: string) => {
      const again = (delay: number) => timers.set(clusterID, window.setTimeout(() => void poll(clusterID), delay));
      if (controller.signal.aborted) return;
      if (document.hidden) { again(1000); return; }
      try {
        mergeList(clusterID, await listNodeOperations(clusterID, controller.signal));
        failedPolls.current[clusterID] = 0;
      } catch {
        if (!controller.signal.aborted) failedPolls.current[clusterID] = (failedPolls.current[clusterID] ?? 0) + 1;
      }
      if (controller.signal.aborted) return;
      const failures = failedPolls.current[clusterID];
      const pending = entriesRef.current.some((entry) => entry.clusterID === clusterID && entryOutcome(entry) === "active");
      again(failures ? removalNextPollDelayMs(failures) : pending ? 3000 : 30_000);
    };
    clusterIDs.forEach((clusterID) => void poll(clusterID));
    return () => {
      controller.abort();
      timers.forEach((timer) => window.clearTimeout(timer));
    };
  }, [clusterIDs, entriesRef, mergeList, nodeRevision, pollRevision]);
}

const dropByKey = (key: string) => (notifications: RemovalNotification[]) =>
  notifications.filter((item) => item.key !== key);

// What the removals have to say, one notification for each, the latest last.
function useRemovalNotifications(zh: boolean) {
  const [completionRevision, setCompletionRevision] = useState(0);
  const [notifications, setNotifications] = useState<RemovalNotification[]>([]);
  const finished = useRef(new Set<string>());

  const dropNotification = useCallback((key: string) => setNotifications(dropByKey(key)), []);
  const notify = useCallback(
    (notification: RemovalNotification) => setNotifications((current) => [...dropByKey(notification.key)(current), notification]),
    [],
  );
  const notifyTerminal = useCallback(
    (key: string, nodeName: string, operation: NodeOperation, existing?: RemovalEntry) => {
      const outcome = removalOutcome(operation);
      const operationKey = `${key}:${operation.metadata.name}`;
      // Notify on a transition this session saw, or on a terminal operation created just now,
      // not on historical Blocked operations loaded when the page opens.
      const transitioned = !!existing?.operation && removalIsActive(existing.operation);
      const createdAt = Date.parse(operation.metadata.creationTimestamp ?? "");
      const justCreated = Number.isFinite(createdAt) && Date.now() - createdAt < 60_000;
      const isNews = (transitioned || justCreated) && !finished.current.has(operationKey);
      if (outcome === "active" || !isNews) return;
      finished.current.add(operationKey);
      const succeeded = outcome === "succeeded";
      const message = succeeded ? bilingual(zh)(`${nodeName} 已删除`, `${nodeName} was removed`) : removalFailureMessage(operation);
      notify({ key, outcome, message });
      if (succeeded) {
        setCompletionRevision((revision) => revision + 1);
        window.setTimeout(() => dropNotification(key), 6000);
      }
    },
    [dropNotification, notify, zh],
  );

  return { completionRevision, notifications, notify, dropNotification, notifyTerminal };
}

// What is kept of a removal once the server has it: when it was first seen here stays its start.
function followedEntry(clusterID: string, operation: NodeOperation, existing?: RemovalEntry): RemovalEntry {
  const createdAt = Date.parse(operation.metadata.creationTimestamp ?? "");
  return {
    clusterID,
    nodeName: operation.spec.nodeName,
    nodeUID: operation.spec.nodeUID ?? existing?.nodeUID ?? "",
    startedAt: existing?.startedAt ?? (createdAt || Date.now()),
    operation,
    operationName: operation.metadata.name,
  };
}

type ListedNode = { name: string; creationTimestamp?: string };

// The creation time of each listed node, by cluster and name, and a revision that moves when a cluster's nodes change.
function useNodeCreations() {
  const nodeCreations = useRef<Record<string, Record<string, string | undefined>>>({});
  const [nodeRevision, setNodeRevision] = useState(0);
  const registerNodes = useCallback((clusterID: string, nodes: ListedNode[]) => {
    const previous = nodeCreations.current[clusterID] ?? {};
    if (Object.keys(previous).length === nodes.length && nodes.every((node) => previous[node.name] === node.creationTimestamp)) return;
    nodeCreations.current = { ...nodeCreations.current, [clusterID]: Object.fromEntries(nodes.map((node) => [node.name, node.creationTimestamp])) };
    setNodeRevision((revision) => revision + 1);
  }, []);
  return { nodeCreations, nodeRevision, registerNodes };
}

// The removals this session follows, one for each node, kept over a reload.
function useRemovalEntries(notifyTerminal: ReturnType<typeof useRemovalNotifications>["notifyTerminal"]) {
  const [entries, setEntries] = useState<RemovalEntry[]>(readStoredRemovals);
  const entriesRef = useRef(entries);
  const { nodeCreations, nodeRevision, registerNodes } = useNodeCreations();

  const save = useCallback((next: RemovalEntry[]) => {
    entriesRef.current = next;
    setEntries(next);
    persistRemovals(next);
  }, []);

  const entryAt = useCallback((key: string) => entriesRef.current.find((entry) => entryKey(entry) === key), []);

  const mergeOperation = useCallback(
    (clusterID: string, operation: NodeOperation) => {
      const nodeName = operation.spec.nodeName;
      const key = removalOperationKey(clusterID, nodeName);
      const existing = entryAt(key);
      if (!removalAppliesToNode(operation, nodeCreations.current[clusterID]?.[nodeName])) {
        if (existing) save(withoutKey(entriesRef.current, key));
        return;
      }
      notifyTerminal(key, nodeName, operation, existing);
      save([...withoutKey(entriesRef.current, key), followedEntry(clusterID, operation, existing)]);
    },
    [entryAt, nodeCreations, notifyTerminal, save],
  );

  const mergeList = useCallback(
    (clusterID: string, operations: NodeOperation[]) => {
      const dismissed = readDismissed();
      const removals = operations.filter((operation) => operation.spec.action === "Remove");
      for (const name of new Set(removals.map((removal) => removal.spec.nodeName))) {
        // While a removal is being asked for, the list still has the one before it.
        const asking = entriesRef.current.some(
          (entry) => entry.clusterID === clusterID && entry.nodeName === name && !entry.operation && !entry.operationName,
        );
        const latest = latestRemovalOperation(removals, name)!;
        if (!asking && !dismissed.has(latest.metadata.name)) mergeOperation(clusterID, latest);
      }
      // A stored operation the list no longer has was deleted: forget it.
      const listed = new Set(removals.map((removal) => removal.metadata.name));
      const isGone = (entry: RemovalEntry) =>
        entry.clusterID === clusterID && !entry.operation && Boolean(entry.operationName) && !listed.has(entry.operationName!);
      if (entriesRef.current.some(isGone)) save(entriesRef.current.filter((entry) => !isGone(entry)));
    },
    [mergeOperation, save],
  );

  return { entries, entriesRef, entryAt, save, mergeOperation, mergeList, registerNodes, nodeRevision };
}

// The removals of the clusters a page registered: read, asked for again, and dismissed.
export function useRemovalStore(zh: boolean) {
  const { completionRevision, notifications, notify, dropNotification, notifyTerminal } = useRemovalNotifications(zh);
  const { entries, entriesRef, entryAt, save, mergeOperation, mergeList, registerNodes, nodeRevision } = useRemovalEntries(notifyTerminal);
  const [clusterIDs, setClusterIDs] = useState<string[]>(() => [...new Set(entries.map((entry) => entry.clusterID))]);
  const [pollRevision, setPollRevision] = useState(0);

  const registerClusters = useCallback((ids: string[]) => {
    setClusterIDs((current) => ids.every((id) => current.includes(id)) ? current : [...new Set([...current, ...ids])]);
  }, []);

  // Every press is a request of its own: the server keeps ended removals and answers a repeated ID with the old one,
  // and refuses a second removal while one runs. A press it refuses leaves the entry as it was.
  const submit = useCallback(
    async (clusterID: string, nodeName: string, nodeUID: string) => {
      const key = removalOperationKey(clusterID, nodeName);
      const existing = entryAt(key);
      dropNotification(key);
      save([...withoutKey(entriesRef.current, key), { clusterID, nodeName, nodeUID, startedAt: Date.now() }]);
      try {
        mergeOperation(clusterID, await stationsApi.removeNode(clusterID, nodeName, `remove-${randomUUID()}`, nodeUID || undefined));
      } catch (reason) {
        save([...withoutKey(entriesRef.current, key), ...(existing ? [existing] : [])]);
        throw reason;
      } finally {
        setPollRevision((revision) => revision + 1);
      }
    },
    [dropNotification, entriesRef, entryAt, mergeOperation, save],
  );

  const retry = useCallback(async (clusterID: string, nodeName: string) => {
    const key = removalOperationKey(clusterID, nodeName);
    const entry = entryAt(key);
    if (!entry) return;
    try {
      await submit(clusterID, nodeName, entry.nodeUID || entry.operation?.spec.nodeUID || "");
    } catch (reason) {
      const message = bilingual(zh)(`${nodeName} 的删除没有提交：`, `The removal of ${nodeName} was not submitted: `) + (reason as Error).message;
      notify({ key, outcome: "failed", message });
    }
  }, [entryAt, notify, submit, zh]);

  const dismiss = useCallback((clusterID: string, nodeName: string) => {
    const key = removalOperationKey(clusterID, nodeName);
    const operation = entryAt(key)!.operation!;
    addDismissed(operation.metadata.name);
    save(withoutKey(entriesRef.current, key));
    dropNotification(key);
  }, [dropNotification, entriesRef, entryAt, save]);

  useRemovalPoller(clusterIDs, entriesRef, mergeList, nodeRevision, pollRevision);

  return { entries, completionRevision, notifications, dropNotification, registerClusters, registerNodes, submit, retry, dismiss };
}
