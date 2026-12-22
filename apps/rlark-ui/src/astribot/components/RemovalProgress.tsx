import { useCallback, useEffect, useMemo, useRef, useState, type MutableRefObject, type ReactNode } from "react";
import { CheckCircle2, ChevronDown, ChevronUp, CircleX, LoaderCircle, X } from "lucide-react";
import { selfHealApi, stationsApi, type NodeOperation } from "../api";
import {
  durationLabel,
  latestRemovalOperation,
  removalAppliesToNode,
  removalFailureMessage,
  removalIsActive,
  removalNextPollDelayMs,
  removalOperationKey,
  removalOutcome,
  removalStageProgress,
  removalStages,
  removalStuckState,
  parseStoredRemovals,
} from "../lib/nodeRemoval";
import { RemovalOperationDrawer, RemovalStageStepper } from "./RemovalOperationDrawer";
import { bilingual } from "../i18n";
import { randomUUID } from "../lib/randomUUID";
import { readOperationPages } from "../lib/robotRejoinTask";
import { RemovalProgressContext, type RemovalEntry, type RemovalNotification } from "./removalProgressContext";
import "./RemovalProgress.css";

const STORAGE_KEY = "rlark-node-removals-v1";

function elapsed(startedAt: number): string {
  const seconds = Math.max(0, Math.floor((Date.now() - startedAt) / 1000));
  return seconds < 60 ? `${seconds}s` : `${Math.floor(seconds / 60)}m${String(seconds % 60).padStart(2, "0")}s`;
}

const keyOf = (entry: RemovalEntry) => removalOperationKey(entry.clusterID, entry.nodeName);
const without = (entries: RemovalEntry[], key: string) => entries.filter((entry) => keyOf(entry) !== key);
const dropNotification = (key: string) => (notifications: RemovalNotification[]) =>
  notifications.filter((item) => item.key !== key);

function useRemovalPoller(
  clusterIDs: string[],
  entriesRef: MutableRefObject<RemovalEntry[]>,
  mergeOperation: (clusterID: string, operation: NodeOperation) => void,
  save: (next: RemovalEntry[]) => void,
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
        const items = await readOperationPages((pageToken) => stationsApi.listNodeOperations(clusterID, controller.signal, pageToken));
        failedPolls.current[clusterID] = 0;
        const relevant = items.filter((item) => item.spec.action === "Remove");
        for (const name of new Set(relevant.map((item) => item.spec.nodeName))) {
          // While a removal is being asked for, the list still has the one before it.
          const asking = entriesRef.current.some(
            (entry) => entry.clusterID === clusterID && entry.nodeName === name && !entry.operation && !entry.operationName,
          );
          const latest = latestRemovalOperation(relevant, name);
          if (latest && !asking) mergeOperation(clusterID, latest);
        }
        // A stored operation the list no longer has was deleted: forget it.
        const returnedNames = new Set(relevant.map((item) => item.metadata.name));
        const current = entriesRef.current;
        const unresolved = current.filter(
          (entry) => entry.clusterID === clusterID && !entry.operation && entry.operationName && !returnedNames.has(entry.operationName),
        );
        if (unresolved.length) save(current.filter((entry) => !unresolved.includes(entry)));
      } catch {
        if (!controller.signal.aborted) failedPolls.current[clusterID] = (failedPolls.current[clusterID] ?? 0) + 1;
      }
      if (controller.signal.aborted) return;
      const failures = failedPolls.current[clusterID];
      const pending = entriesRef.current.some(
        (entry) => entry.clusterID === clusterID && (!entry.operation || removalIsActive(entry.operation)),
      );
      if (failures || pending) again(failures ? removalNextPollDelayMs(failures) : 3000);
    };
    clusterIDs.forEach((clusterID) => void poll(clusterID));
    return () => {
      controller.abort();
      timers.forEach((timer) => window.clearTimeout(timer));
    };
  }, [clusterIDs, entriesRef, mergeOperation, nodeRevision, pollRevision, save]);
}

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

function readStoredRemovals(): RemovalEntry[] {
  try {
    return parseStoredRemovals(sessionStorage.getItem(STORAGE_KEY)).map((entry) => ({ ...entry, nodeUID: "" }));
  } catch {
    return [];
  }
}

function useRemovalStore(zh: boolean) {
  const [entries, setEntries] = useState<RemovalEntry[]>(readStoredRemovals);
  const entriesRef = useRef(entries);
  const [clusterIDs, setClusterIDs] = useState<string[]>(() => [...new Set(entries.map((entry) => entry.clusterID))]);
  // Creation time of each listed node, by cluster and name.
  const nodeCreations = useRef<Record<string, Record<string, string | undefined>>>({});
  const [nodeRevision, setNodeRevision] = useState(0);
  const [pollRevision, setPollRevision] = useState(0);
  const { completionRevision, notifications, setNotifications, notifyTerminal } = useRemovalNotifications(zh);

  const save = useCallback((next: RemovalEntry[]) => {
    entriesRef.current = next;
    setEntries(next);
    persistRemovals(next);
  }, []);

  const mergeOperation = useCallback(
    (clusterID: string, operation: NodeOperation) => {
      if (operation.spec.action !== "Remove") return;
      const nodeName = operation.spec.nodeName;
      const key = removalOperationKey(clusterID, nodeName);
      if (!removalAppliesToNode(operation, undefined, nodeCreations.current[clusterID]?.[nodeName])) {
        if (entriesRef.current.some((entry) => keyOf(entry) === key)) save(without(entriesRef.current, key));
        return;
      }
      const existing = entriesRef.current.find((entry) => keyOf(entry) === key);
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

  const registerClusters = useCallback((ids: string[]) => {
    setClusterIDs((current) => [...new Set([...current, ...ids])]);
  }, []);

  const registerNodes = useCallback((clusterID: string, nodes: Array<{ name: string; creationTimestamp?: string }>) => {
    const previous = nodeCreations.current[clusterID] ?? {};
    if (Object.keys(previous).length === nodes.length && nodes.every((node) => previous[node.name] === node.creationTimestamp)) return;
    nodeCreations.current = { ...nodeCreations.current, [clusterID]: Object.fromEntries(nodes.map((node) => [node.name, node.creationTimestamp])) };
    setNodeRevision((revision) => revision + 1);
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
    [mergeOperation, save, setNotifications],
  );

  const dismiss = useCallback((clusterID: string, nodeName: string) => {
    const key = removalOperationKey(clusterID, nodeName);
    save(without(entriesRef.current, key));
    setNotifications(dropNotification(key));
  }, [save, setNotifications]);

  useRemovalPoller(clusterIDs, entriesRef, mergeOperation, save, nodeRevision, pollRevision);

  return { entries, completionRevision, notifications, setNotifications, registerClusters, registerNodes, submit, dismiss };
}

// Owns node-removal operations for the authenticated administrator shell.
export function RemovalProgressProvider({ children, zh, compact = false }: { children: ReactNode; zh: boolean; compact?: boolean }) {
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
    entries.find((entry) => !entry.operation || removalIsActive(entry.operation)) ??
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

function RemovalToast({ toast, hasTaskCard, zh, onView, onRetry, onDismiss }: {
  toast: RemovalNotification; hasTaskCard: boolean; zh: boolean;
  onView: () => void; onRetry: () => void; onDismiss: () => void;
}) {
  const t = bilingual(zh);
  return (
    <div className={`removal-toast ${toast.outcome}${hasTaskCard ? " has-task-card" : ""}`} role="alert">
      <span>{toast.message}</span>
      <button className="secondary-button" type="button" onClick={onView}>{t("查看", "View")}</button>
      {toast.outcome === "failed" && (
        <button className="secondary-button" type="button" onClick={onRetry}>{t("重试", "Retry")}</button>
      )}
      <button className="icon-button" aria-label={t("关闭提示", "Dismiss notification")} type="button" onClick={onDismiss}>
        <X size={14} />
      </button>
    </div>
  );
}

// The floating card for the removal the administrator most needs to see:
// the first running one, else the first that failed.
function RemovalTaskCard({ entry, collapsed, onToggle, onOpen, zh }: {
  entry: RemovalEntry;
  collapsed: boolean;
  onToggle: () => void;
  onOpen: () => void;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const { operation, nodeName } = entry;
  const { stage, currentLabel, completedLabel, done, stuck, noProgressMs } = removalStuckState(operation, zh);
  const outcome = operation ? removalOutcome(operation) : "active";
  const title = {
    succeeded: t(`${nodeName} 已删除`, `${nodeName} was removed`),
    failed: t(`${nodeName} 删除失败`, `${nodeName} removal failed`),
    active: t(`正在删除 ${nodeName}`, `Removing ${nodeName}`),
  };
  return (
    <section className={`removal-task-card${collapsed ? " is-collapsed" : ""}`} aria-label={t("节点删除任务", "Node removal task")}>
      <header>
        <span className="removal-task-icon">
          {outcome === "succeeded" ? <CheckCircle2 size={17} /> : outcome === "failed" ? <CircleX size={17} /> : <LoaderCircle size={17} />}
        </span>
        <div>
          <strong>{title[outcome]}</strong>
          <small>{currentLabel} · {t("已用", "Elapsed")} {elapsed(entry.startedAt)}</small>
          {stuck && (
            <small className="removal-stuck-inline">
              {t(
                `长时间无进展 · 已用 ${durationLabel(noProgressMs, true)} · 最后完成阶段：${completedLabel}`,
                `No progress for ${durationLabel(noProgressMs, false)} · Last completed stage: ${completedLabel}`,
              )}
            </small>
          )}
        </div>
        <button className="icon-button" type="button" aria-label={collapsed ? t("展开", "Expand") : t("收起", "Collapse")} onClick={onToggle}>
          {collapsed ? <ChevronDown size={16} /> : <ChevronUp size={16} />}
        </button>
      </header>
      {!collapsed && (
        <>
          <div className="removal-task-progress"><i style={{ width: `${removalStageProgress(stage)}%` }} /></div>
          <RemovalStageStepper done={done} iconSize={13} zh={zh} />
          {stuck && (
            <div className="removal-stuck-callout" role="status">
              {t(
                "成员集群或机器可能不可达；操作仍在服务端等待。",
                "The member cluster or machine may be unreachable. The operation is still waiting on the server.",
              )}
            </div>
          )}
          <footer>
            <span>{t("阶段", "Stage")} {Math.min(done + 1, removalStages.length)}/{removalStages.length}</span>
            <button className="secondary-button" type="button" onClick={onOpen}>{t("查看详情", "View details")}</button>
          </footer>
        </>
      )}
    </section>
  );
}
