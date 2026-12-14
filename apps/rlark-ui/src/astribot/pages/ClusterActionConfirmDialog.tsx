import { useEscape } from "../components/dialogKeyboard";
import { clusterActions, type ClusterAction } from "../lib/clusterActions";
import type { ClusterSummary } from "./ClusterDetail";

export function ClusterActionConfirmDialog({
  cluster,
  action,
  zh,
  pending,
  error,
  onClose,
  onConfirm,
}: {
  cluster: ClusterSummary;
  action: ClusterAction;
  zh: boolean;
  pending: boolean;
  error: string;
  onClose: () => void;
  onConfirm: () => Promise<void>;
}) {
  useEscape(onClose, pending);

  const danger = action === "delete";
  const content = {
    danger,
    description: clusterActions[action].description[zh ? 0 : 1],
    ...(danger
      ? {
          eyebrow: zh ? "危险操作" : "Danger zone",
          title: zh ? "确认删除集群？" : "Delete this cluster?",
          confirm: zh ? "确认删除" : "Delete cluster",
          pending: zh ? "删除中…" : "Deleting…",
        }
      : {
          eyebrow: zh ? "集群操作" : "Cluster action",
          title: zh ? "确认执行集群操作？" : "Confirm cluster action?",
          confirm: zh ? "确认执行" : "Confirm",
          pending: zh ? "处理中…" : "Processing…",
        }),
  };

  return (
    <div
      className="modal-backdrop job-lifecycle-backdrop"
      onMouseDown={(event) =>
        event.target === event.currentTarget && !pending && onClose()
      }
    >
      <section
        className="modal job-lifecycle-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="cluster-action-title"
      >
        <div className="job-lifecycle-head cluster-action-confirm-head">
          <div>
            <span className="eyebrow">{content.eyebrow}</span>
            <h2 id="cluster-action-title">{content.title}</h2>
          </div>
          <button
            className="icon-button"
            onClick={onClose}
            disabled={pending}
            aria-label={zh ? "关闭" : "Close"}
          >
            ×
          </button>
        </div>
        <div className="job-lifecycle-body">
          <p>{content.description}</p>
          <div className="delete-job-target">
            <span>{zh ? "目标集群" : "Target cluster"}</span>
            <strong>{cluster.name}</strong>
          </div>
          {error && (
            <div className="delete-job-error" role="alert">
              {error}
            </div>
          )}
        </div>
        <div className="job-lifecycle-actions">
          <button
            className="secondary-button"
            onClick={onClose}
            disabled={pending}
          >
            {zh ? "取消" : "Cancel"}
          </button>
          <button
            className={content.danger ? "danger-button" : "primary-button"}
            onClick={() => void onConfirm()}
            disabled={pending}
          >
            {pending ? content.pending : content.confirm}
          </button>
        </div>
      </section>
    </div>
  );
}
