import { useEffect, useState } from "react";
import { RefreshCw, Server, X } from "lucide-react";
import type { NodeOperation } from "../api";
import { useEscape } from "../components/dialogKeyboard";
import { NodeName, type NodeRef } from "../components/NodeName";
import { bilingual } from "../i18n";
import { operationStatusClass, pollNodeOperation, readNodeOperations } from "../lib/nodeOperation";

type NodeLookup = (namespace: string, name: string) => NodeRef;

function OperationPhase({ operation }: { operation: NodeOperation }) {
  const phase = operation.status?.phase;
  return (
    <span className={`status ${operationStatusClass(phase)}`}>
      <i />
      {phase ?? "Pending"}
    </span>
  );
}

function OperationRow({ operation, nodeAt, onOpen }: {
  operation: NodeOperation;
  nodeAt: NodeLookup;
  onOpen: () => void;
}) {
  return (
    <button
      type="button"
      className="station-operation-history-row"
      onClick={onOpen}
    >
      <span>
        <strong>
          <NodeName node={nodeAt(operation.metadata.namespace, operation.spec.nodeName)} />
        </strong>
        <small className="muted">
          {operation.spec.action} · {operation.status?.stage ?? "—"}
        </small>
      </span>
      <OperationPhase operation={operation} />
    </button>
  );
}

function NodeOperationDrawer({ operation, error, zh, nodeAt, onClose }: {
  operation: NodeOperation;
  error: string;
  zh: boolean;
  nodeAt: NodeLookup;
  onClose: () => void;
}) {
  const t = bilingual(zh);
  const close = t("关闭", "Close");
  useEscape(onClose, false);
  return (
    <>
      <div className="addon-drawer-overlay stations-operation-overlay" onClick={onClose} />
      <aside
        className="addon-drawer station-drawer station-operation-drawer"
        role="dialog"
        aria-modal="true"
        aria-labelledby="station-operation-title"
      >
        <div className="addon-drawer-header station-drawer-header">
          <div>
            <span className="eyebrow">
              <Server size={13} />
              Station
            </span>
            <h3 id="station-operation-title">{t("节点操作状态", "Node operation status")}</h3>
            <small className="muted">
              {operation.spec.action} ·{" "}
              <NodeName node={nodeAt(operation.metadata.namespace, operation.spec.nodeName)} />
            </small>
          </div>
          <button type="button" className="icon-button" aria-label={close} title={close} onClick={onClose}>
            <X size={16} />
          </button>
        </div>
        <div className="addon-drawer-body station-drawer-body">
          <section className="station-drawer-section station-join-progress" aria-live="polite">
            <OperationPhase operation={operation} />
            <strong>{operation.status?.stage ?? t("等待控制器", "Waiting for controller")}</strong>
            <small className="muted">{operation.metadata.name}</small>
            {operation.status?.conditions?.map((condition) => (
              <div key={condition.type} className="station-join-condition">
                <strong>{condition.reason ?? condition.type}</strong>
                <small className="muted">{condition.message}</small>
              </div>
            ))}
            {error && <div className="cert-error" role="alert">{error}</div>}
          </section>
        </div>
        <div className="addon-drawer-footer">
          <button type="button" className="secondary-button" onClick={onClose}>{close}</button>
        </div>
      </aside>
    </>
  );
}

// The operations of a cluster, and the one shown: read at once and every 3 s until it ends or is closed.
function useNodeOperations(clusterID: string) {
  const [operations, setOperations] = useState<NodeOperation[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [shown, setShown] = useState<NodeOperation>();
  const [shownError, setShownError] = useState("");

  const load = async () => {
    setLoading(true);
    setError("");
    try {
      setOperations(await readNodeOperations(clusterID));
    } catch (reason) {
      setError((reason as Error).message);
    } finally {
      setLoading(false);
    }
  };
  useEffect(() => {
    void load();
    // The panel is keyed by its cluster.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const shownName = shown?.metadata.name;
  useEffect(() => {
    if (!shownName) return;
    const controller = new AbortController();
    void pollNodeOperation(shownName, clusterID, {
      intervalMs: 3000,
      maxAttempts: Infinity,
      signal: controller.signal,
      onUpdate: (operation) => {
        setShownError("");
        setShown((current) => (current?.metadata.name === shownName ? operation : current));
        setOperations((current) =>
          current.map((item) => (item.metadata.name === shownName ? operation : item)),
        );
      },
      onError: (reason) => setShownError((reason as Error).message),
    });
    return () => controller.abort();
  }, [shownName, clusterID]);

  const show = (operation?: NodeOperation) => {
    setShown(operation);
    setShownError("");
  };
  return { operations, loading, error, load, shown, shownError, show };
}

// The node operations of one cluster (joins and removals), each opened in a drawer that follows it while it runs.
export function NodeOperations({ clusterID, zh, nodeAt }: {
  clusterID: string;
  zh: boolean;
  nodeAt: NodeLookup;
}) {
  const t = bilingual(zh);
  const { operations, loading, error, load, shown, shownError, show } = useNodeOperations(clusterID);
  return (
    <>
      <section className="station-operation-history-panel">
        <div className="station-operation-history-heading">
          <strong>{t("节点操作记录", "Node operations")}</strong>
          <button
            type="button"
            className="icon-button"
            onClick={() => void load()}
            disabled={loading}
            aria-label={t("刷新操作记录", "Refresh operations")}
            title={t("刷新", "Refresh")}
          >
            <RefreshCw size={15} />
          </button>
        </div>
        {error && <div className="cert-error" role="alert">{error}</div>}
        {operations.length === 0 ? (
          <small className="muted">
            {loading ? t("正在加载…", "Loading…") : t("该集群没有操作记录", "No operations for this cluster")}
          </small>
        ) : (
          <div className="station-operation-history-list">
            {operations.map((operation) => (
              <OperationRow
                key={`${operation.metadata.namespace}/${operation.metadata.name}`}
                operation={operation}
                nodeAt={nodeAt}
                onOpen={() => show(operation)}
              />
            ))}
          </div>
        )}
      </section>
      {shown && (
        <NodeOperationDrawer
          operation={shown}
          error={shownError}
          zh={zh}
          nodeAt={nodeAt}
          onClose={() => show()}
        />
      )}
    </>
  );
}
