import { useCallback, useEffect, useRef, useState, type MutableRefObject } from "react";
import { stationsApi, type NodeOperation } from "../api";
import { bilingual } from "../i18n";
import { removalFailureMessage, removalIsActive, removalNextPollDelayMs, removalOutcome } from "../lib/nodeRemoval";
import { operationCreatedAt } from "../lib/nodeOperation";
import { listNodeOperations } from "../lib/nodeOperationReads";
import { pollSerially } from "../lib/pollSerially";
import { randomUUID } from "../lib/randomUUID";
import { clusterNodeKey } from "../lib/stationKeys";
import {
  addDismissed, entryAt, entryKey, entryOutcome, followOperation, followOperations, persistRemovals, readStoredRemovals,
  withoutKey, type NodeCreations,
} from "./removalEntries";
import type { RemovalEntry, RemovalNotification } from "./removalProgressContext";

// Reads each cluster's operations: every 3 s while one of its removals is unfinished, less often after failed reads, and
// otherwise every 30 s, for the removals started elsewhere.
function useRemovalPoller({ clusterIDs, entriesRef, mergeList, revision }: {
  clusterIDs: string[];
  entriesRef: MutableRefObject<RemovalEntry[]>;
  mergeList: (clusterID: string, operations: NodeOperation[]) => void;
  // Another one reads every cluster anew at once.
  revision: number;
}) {
  const failedPolls = useRef<Record<string, number>>({});
  useEffect(() => {
    const read = async (clusterID: string, signal: AbortSignal) => {
      if (document.hidden) return 1000;
      try {
        mergeList(clusterID, await listNodeOperations(clusterID, signal));
      } catch {
        if (signal.aborted) return;
        const failures = (failedPolls.current[clusterID] ?? 0) + 1;
        failedPolls.current[clusterID] = failures;
        return removalNextPollDelayMs(failures);
      }
      failedPolls.current[clusterID] = 0;
      const pending = entriesRef.current.some((entry) => entry.clusterID === clusterID && entryOutcome(entry) === "active");
      return pending ? 3000 : 30_000;
    };
    const stops = clusterIDs.map((clusterID) => pollSerially((signal) => read(clusterID, signal)));
    return () => stops.forEach((stop) => stop());
  }, [clusterIDs, entriesRef, mergeList, revision]);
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
    (key: string, operation: NodeOperation, existing?: RemovalEntry) => {
      const { nodeName } = operation.spec;
      const outcome = removalOutcome(operation);
      const operationKey = `${key}:${operation.metadata.name}`;
      // Notify on a transition this session saw, or on a terminal operation created just now,
      // not on historical Blocked operations loaded when the page opens.
      const transitioned = !!existing?.operation && removalIsActive(existing.operation);
      const justCreated = Date.now() - operationCreatedAt(operation) < 60_000;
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

type ListedNode = { name: string; creationTimestamp?: string };

// The creation time of each listed node, by cluster and name, and a revision that moves when a cluster's nodes change.
function useNodeCreations() {
  const nodeCreations = useRef<Record<string, NodeCreations>>({});
  const [nodeRevision, setNodeRevision] = useState(0);
  const registerNodes = useCallback((clusterID: string, nodes: ListedNode[]) => {
    const previous = nodeCreations.current[clusterID] ?? {};
    const sameCount = Object.keys(previous).length === nodes.length;
    if (sameCount && nodes.every((node) => previous[node.name] === node.creationTimestamp)) return;
    const creations = Object.fromEntries(nodes.map((node) => [node.name, node.creationTimestamp]));
    nodeCreations.current = { ...nodeCreations.current, [clusterID]: creations };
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

  // Shows what the server's operations made of the entries, and tells of the removals that ended with it.
  const follow = useCallback((next: RemovalEntry[]) => {
    const previous = entriesRef.current;
    if (next === previous) return;
    for (const entry of next) {
      if (previous.includes(entry)) continue;
      const key = entryKey(entry);
      notifyTerminal(key, entry.operation!, entryAt(previous, key));
    }
    save(next);
  }, [notifyTerminal, save]);

  const mergeOperation = useCallback((clusterID: string, operation: NodeOperation) => {
    follow(followOperation(entriesRef.current, clusterID, operation, nodeCreations.current[clusterID]));
  }, [follow, nodeCreations]);

  const mergeList = useCallback((clusterID: string, operations: NodeOperation[]) => {
    follow(followOperations(entriesRef.current, clusterID, operations, nodeCreations.current[clusterID]));
  }, [follow, nodeCreations]);

  return { entries, entriesRef, save, mergeOperation, mergeList, registerNodes, nodeRevision };
}

// The removals of the clusters a page registered: read, asked for again, and dismissed.
export function useRemovalStore(zh: boolean) {
  const { completionRevision, notifications, notify, dropNotification, notifyTerminal } = useRemovalNotifications(zh);
  const { entries, entriesRef, save, mergeOperation, mergeList, registerNodes, nodeRevision } =
    useRemovalEntries(notifyTerminal);
  const [clusterIDs, setClusterIDs] = useState<string[]>(() => [...new Set(entries.map((entry) => entry.clusterID))]);
  const [pollRevision, setPollRevision] = useState(0);

  const registerClusters = useCallback((ids: string[]) => {
    setClusterIDs((current) => ids.every((id) => current.includes(id)) ? current : [...new Set([...current, ...ids])]);
  }, []);

  // Every press is a request of its own: the server keeps ended removals and answers a repeated ID with the old one,
  // and refuses a second removal while one runs. A press it refuses leaves the entry as it was.
  const submit = useCallback(
    async (clusterID: string, nodeName: string, nodeUID: string) => {
      const key = clusterNodeKey(clusterID, nodeName);
      const existing = entryAt(entriesRef.current, key);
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
    [dropNotification, entriesRef, mergeOperation, save],
  );

  const retry = useCallback(async (clusterID: string, nodeName: string) => {
    const key = clusterNodeKey(clusterID, nodeName);
    try {
      await submit(clusterID, nodeName, entryAt(entriesRef.current, key)!.nodeUID);
    } catch (reason) {
      const notSubmitted = bilingual(zh)(`${nodeName} 的删除没有提交：`, `The removal of ${nodeName} was not submitted: `);
      notify({ key, outcome: "failed", message: notSubmitted + (reason as Error).message });
    }
  }, [entriesRef, notify, submit, zh]);

  const dismiss = useCallback((clusterID: string, nodeName: string) => {
    const key = clusterNodeKey(clusterID, nodeName);
    const operation = entryAt(entriesRef.current, key)!.operation!;
    addDismissed(operation.metadata.name);
    save(withoutKey(entriesRef.current, key));
    dropNotification(key);
  }, [dropNotification, entriesRef, save]);

  // Both only grow, so either one moving moves the sum.
  useRemovalPoller({ clusterIDs, entriesRef, mergeList, revision: nodeRevision + pollRevision });

  return { entries, completionRevision, notifications, dropNotification, registerClusters, registerNodes, submit, retry, dismiss };
}
