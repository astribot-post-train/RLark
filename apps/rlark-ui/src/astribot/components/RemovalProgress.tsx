import { useCallback, useEffect, useMemo, useRef, useState, type MutableRefObject, type ReactNode } from "react";
import { selfHealApi, type NodeOperation } from "../api";
import { bilingual } from "../i18n";
import {
  latestRemovalOperation, parseStoredRemovals, removalAppliesToNode, removalFailureMessage, removalIsActive,
  removalNextPollDelayMs, removalOperationKey, removalOutcome,
} from "../lib/nodeRemoval";
import { listNodeOperations } from "../lib/nodeOperation";
import { randomUUID } from "../lib/randomUUID";
import { RemovalTaskCard, RemovalToast } from "./RemovalNotices";
import { RemovalOperationDrawer } from "./RemovalOperationDrawer";
import { RemovalProgressContext, type RemovalEntry, type RemovalNotification } from "./removalProgressContext";
import "./RemovalProgress.css";

const STORAGE_KEY = "rlark-node-removals-v1";
const DISMISSED_KEY = "rlark-dismissed-node-removals-v1";

const keyOf = (entry: RemovalEntry) => removalOperationKey(entry.clusterID, entry.nodeName);
const isUnfinished = (entry: RemovalEntry) => !entry.operation || removalIsActive(entry.operation);
const without = (entries: RemovalEntry[], key: string) => entries.filter((entry) => keyOf(entry) !== key);
const dropNotification = (key: string) => (notifications: RemovalNotification[]) =>
  notifications.filter((item) => item.key !== key);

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
      const pending = entriesRef.current.some((entry) => entry.clusterID === clusterID && isUnfinished(entry));
      again(failures ? removalNextPollDelayMs(failures) : pending ? 3000 : 30_000);
    };
    clusterIDs.forEach((clusterID) => void poll(clusterID));
    return () => {
      controller.abort();
      timers.forEach((timer) => window.clearTimeout(timer));
    };
  }, [clusterIDs, entriesRef, mergeList, nodeRevision, pollRevision]);
}

const readStoredRemovals = (): RemovalEntry[] =>
  parseStoredRemovals(sessionStorage.getItem(STORAGE_KEY)).map((entry) => ({ ...entry, nodeUID: "" }));

function persistRemovals(next: RemovalEntry[]) {
  try {
    const stored = next.map(({ clusterID, nodeName, operation, operationName, startedAt }) => ({
      clusterID, nodeName, operationName: operation?.metadata.name ?? operationName ?? "", startedAt,
    }));
    sessionStorage.setItem(STORAGE_KEY, JSON.stringify(stored.slice(-10)));
  } catch {
    /* Storage can be unavailable in private browsing. */
  }
}

// The removals dismissed in this tab, by operation name: the server goes on listing them.
const readDismissed = () => new Set<string>(JSON.parse(sessionStorage.getItem(DISMISSED_KEY) ?? "[]"));

function useRemovalNotifications(zh: boolean) {
  const [completionRevision, setCompletionRevision] = useState(0);
  const [notifications, setNotifications] = useState<RemovalNotification[]>([]);
  const finished = useRef(new Set<string>());

  const notifyTerminal = useCallback(
    (key: string, nodeName: string, operation: NodeOperation, existing?: RemovalEntry) => {
      const outcome = removalOutcome(operation);
      const operationKey = `${key}:${operation.metadata.name}`;
      // Notify on a transition this session saw, or on a terminal operation created just now,
      // not on historical Blocked operations loaded when the page opens.
      const transitioned = !!existing?.operation && removalIsActive(existing.operation);
      const createdAt = Date.parse(operation.metadata.creationTimestamp ?? "");
      const justCreated = Number.isFinite(createdAt) && Date.now() - createdAt < 60_000;
      if (outcome === "active" || (!transitioned && !justCreated) || finished.current.has(operationKey)) return;
      finished.current.add(operationKey);
      const succeeded = outcome === "succeeded";
      const message = succeeded ? bilingual(zh)(`${nodeName} 已删除`, `${nodeName} was removed`) : removalFailureMessage(operation);
      setNotifications((current) => [...dropNotification(key)(current), { key, outcome, message }]);
      if (succeeded) {
        setCompletionRevision((revision) => revision + 1);
        window.setTimeout(() => setNotifications(dropNotification(key)), 6000);
      }
    },
    [zh],
  );

  return { completionRevision, notifications, setNotifications, notifyTerminal };
}

// The removals this session follows, one for each node, kept over a reload.
function useRemovalEntries(notifyTerminal: ReturnType<typeof useRemovalNotifications>["notifyTerminal"]) {
  const [entries, setEntries] = useState<RemovalEntry[]>(readStoredRemovals);
  const entriesRef = useRef(entries);
  // Creation time of each listed node, by cluster and name.
  const nodeCreations = useRef<Record<string, Record<string, string | undefined>>>({});
  const [nodeRevision, setNodeRevision] = useState(0);

  const save = useCallback((next: RemovalEntry[]) => {
    entriesRef.current = next;
    setEntries(next);
    persistRemovals(next);
  }, []);

  const mergeOperation = useCallback(
    (clusterID: string, operation: NodeOperation) => {
      const nodeName = operation.spec.nodeName;
      const key = removalOperationKey(clusterID, nodeName);
      const existing = entriesRef.current.find((entry) => keyOf(entry) === key);
      if (!removalAppliesToNode(operation, nodeCreations.current[clusterID]?.[nodeName])) {
        if (existing) save(without(entriesRef.current, key));
        return;
      }
      notifyTerminal(key, nodeName, operation, existing);
      const createdAt = Date.parse(operation.metadata.creationTimestamp ?? "");
      save([...without(entriesRef.current, key), {
        clusterID, nodeName,
        nodeUID: operation.spec.nodeUID ?? existing?.nodeUID ?? "",
        startedAt: existing?.startedAt ?? (createdAt || Date.now()),
        operation,
        operationName: operation.metadata.name,
      }]);
    },
    [notifyTerminal, save],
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

  const registerNodes = useCallback((clusterID: string, nodes: Array<{ name: string; creationTimestamp?: string }>) => {
    const previous = nodeCreations.current[clusterID] ?? {};
    if (Object.keys(previous).length === nodes.length && nodes.every((node) => previous[node.name] === node.creationTimestamp)) return;
    nodeCreations.current = { ...nodeCreations.current, [clusterID]: Object.fromEntries(nodes.map((node) => [node.name, node.creationTimestamp])) };
    setNodeRevision((revision) => revision + 1);
  }, []);

  return { entries, entriesRef, save, mergeOperation, mergeList, registerNodes, nodeRevision };
}

function useRemovalStore(zh: boolean) {
  const { completionRevision, notifications, setNotifications, notifyTerminal } = useRemovalNotifications(zh);
  const { entries, entriesRef, save, mergeOperation, mergeList, registerNodes, nodeRevision } = useRemovalEntries(notifyTerminal);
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
      const existing = entriesRef.current.find((entry) => keyOf(entry) === key);
      setNotifications(dropNotification(key));
      save([...without(entriesRef.current, key), { clusterID, nodeName, nodeUID, startedAt: Date.now() }]);
      try {
        mergeOperation(clusterID, await selfHealApi.removeNode(clusterID, nodeName, `remove-${randomUUID()}`, nodeUID || undefined));
      } catch (reason) {
        save([...without(entriesRef.current, key), ...(existing ? [existing] : [])]);
        throw reason;
      } finally {
        setPollRevision((revision) => revision + 1);
      }
    },
    [entriesRef, mergeOperation, save, setNotifications],
  );

  const dismiss = useCallback((clusterID: string, nodeName: string) => {
    const key = removalOperationKey(clusterID, nodeName);
    const operation = entriesRef.current.find((entry) => keyOf(entry) === key)!.operation!;
    sessionStorage.setItem(DISMISSED_KEY, JSON.stringify([...readDismissed(), operation.metadata.name]));
    save(without(entriesRef.current, key));
    setNotifications(dropNotification(key));
  }, [entriesRef, save, setNotifications]);

  useRemovalPoller(clusterIDs, entriesRef, mergeList, nodeRevision, pollRevision);

  return { entries, completionRevision, notifications, setNotifications, registerClusters, registerNodes, submit, dismiss };
}

type RemovalProgressProps = { children: ReactNode; zh: boolean; compact?: boolean };

// The administrator shell's own element: the notices stand inside it because its class carries the theme.
export function RemovalProgressShell({ className, ...progress }: RemovalProgressProps & { className: string }) {
  return (
    <div className={className}>
      <RemovalProgressProvider {...progress} />
    </div>
  );
}

// Owns node-removal operations for the authenticated administrator shell.
export function RemovalProgressProvider({ children, zh, compact = false }: RemovalProgressProps) {
  const { entries, completionRevision, notifications, setNotifications, registerClusters, registerNodes, submit, dismiss } = useRemovalStore(zh);
  const [drawerKey, setDrawerKey] = useState<string>();
  const [collapsed, setCollapsed] = useState(compact);
  // Away from the node list the task card starts collapsed so it does not cover a form or drawer footer.
  useEffect(() => { if (compact) setCollapsed(true); }, [compact]);

  const entryFor = useCallback(
    (clusterID: string, nodeName: string) => entries.find((entry) => entry.clusterID === clusterID && entry.nodeName === nodeName),
    [entries],
  );
  const start = useCallback(async (input: { clusterID: string; nodeName: string; nodeUID: string }) => {
    const existing = entryFor(input.clusterID, input.nodeName);
    if (existing?.operation && removalIsActive(existing.operation)) {
      setDrawerKey(removalOperationKey(input.clusterID, input.nodeName));
      return;
    }
    await submit(input.clusterID, input.nodeName, input.nodeUID);
  }, [entryFor, submit]);
  const retry = useCallback(async (clusterID: string, nodeName: string) => {
    const entry = entryFor(clusterID, nodeName);
    if (!entry) return;
    try {
      await submit(clusterID, nodeName, entry.nodeUID || entry.operation?.spec.nodeUID || "");
    } catch (reason) {
      const key = keyOf(entry);
      const message = bilingual(zh)(`${nodeName} 的删除没有提交：`, `The removal of ${nodeName} was not submitted: `) + (reason as Error).message;
      setNotifications((current) => [...dropNotification(key)(current), { key, outcome: "failed", message }]);
    }
  }, [entryFor, setNotifications, submit, zh]);

  const value = useMemo(
    () => ({
      entries, entryFor, registerClusters, registerNodes, start, retry, completionRevision,
      openDrawer: (clusterID: string, nodeName: string) => setDrawerKey(removalOperationKey(clusterID, nodeName)),
    }),
    [entries, entryFor, registerClusters, registerNodes, start, retry, completionRevision],
  );
  const toast = notifications[notifications.length - 1];
  const toastEntry = toast && entries.find((entry) => keyOf(entry) === toast.key);
  const drawerEntry = entries.find((entry) => keyOf(entry) === drawerKey);
  const primary =
    entries.find(isUnfinished) ??
    entries.find((entry) => entry.operation && removalOutcome(entry.operation) === "failed");

  return (
    <RemovalProgressContext.Provider value={value}>
      {children}
      {primary && (
        <RemovalTaskCard entry={primary} collapsed={collapsed} onToggle={() => setCollapsed(!collapsed)} onOpen={() => setDrawerKey(keyOf(primary))} zh={zh} />
      )}
      {toast && (
        <RemovalToast
          toast={toast} hasTaskCard={Boolean(primary)} zh={zh}
          onView={() => toastEntry && setDrawerKey(toast.key)}
          onRetry={() => toastEntry && void retry(toastEntry.clusterID, toastEntry.nodeName)}
          onDismiss={() => setNotifications(dropNotification(toast.key))}
        />
      )}
      {drawerEntry && (
        <RemovalOperationDrawer
          entry={drawerEntry}
          onClose={() => setDrawerKey(undefined)}
          onRetry={() => void retry(drawerEntry.clusterID, drawerEntry.nodeName)}
          onDismiss={() => dismiss(drawerEntry.clusterID, drawerEntry.nodeName)}
          zh={zh}
        />
      )}
    </RemovalProgressContext.Provider>
  );
}
