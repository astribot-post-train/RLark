import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";
import { removalIsActive } from "../lib/nodeRemoval";
import { clusterNodeKey } from "../lib/stationKeys";
import { entryKey, entryOutcome } from "./removalEntries";
import { RemovalTaskCard, RemovalToast } from "./RemovalNotices";
import { RemovalOperationDrawer } from "./RemovalOperationDrawer";
import { RemovalProgressContext } from "./removalProgressContext";
import { useRemovalStore } from "./useRemovalStore";
import "./RemovalProgress.css";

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
  const {
    entries, completionRevision, notifications, dropNotification, registerClusters, registerNodes, submit, retry, dismiss,
  } = useRemovalStore(zh);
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
      setDrawerKey(clusterNodeKey(input.clusterID, input.nodeName));
      return;
    }
    await submit(input.clusterID, input.nodeName, input.nodeUID);
  }, [entryFor, submit]);

  const value = useMemo(
    () => ({
      entries, entryFor, registerClusters, registerNodes, start, retry, completionRevision,
      openDrawer: (clusterID: string, nodeName: string) => setDrawerKey(clusterNodeKey(clusterID, nodeName)),
    }),
    [entries, entryFor, registerClusters, registerNodes, start, retry, completionRevision],
  );
  const toast = notifications[notifications.length - 1];
  const toastEntry = toast && entries.find((entry) => entryKey(entry) === toast.key);
  const drawerEntry = entries.find((entry) => entryKey(entry) === drawerKey);
  const primary =
    entries.find((entry) => entryOutcome(entry) === "active") ?? entries.find((entry) => entryOutcome(entry) === "failed");

  return (
    <RemovalProgressContext.Provider value={value}>
      {children}
      {primary && (
        <RemovalTaskCard
          entry={primary} collapsed={collapsed} zh={zh}
          onToggle={() => setCollapsed(!collapsed)} onOpen={() => setDrawerKey(entryKey(primary))}
        />
      )}
      {toast && (
        <RemovalToast
          toast={toast} hasTaskCard={Boolean(primary)} zh={zh}
          onView={() => toastEntry && setDrawerKey(toast.key)}
          onRetry={() => toastEntry && void retry(toastEntry.clusterID, toastEntry.nodeName)}
          onDismiss={() => dropNotification(toast.key)}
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
