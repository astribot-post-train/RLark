import { useEscape } from "../components/dialogKeyboard";
import { bilingual } from "../i18n";
import { clusterActions, type ClusterAction } from "../lib/clusterActions";
import type { ClusterSummary } from "../lib/clusterDisplay";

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

  const t = bilingual(zh);
  const { danger, description } = clusterActions[action];
  const text = danger
    ? {
        eyebrow: t("危险操作", "Danger zone"),
        title: t("确认删除集群？", "Delete this cluster?"),
        confirm: t("确认删除", "Delete cluster"),
        pending: t("删除中…", "Deleting…"),
      }
    : {
        eyebrow: t("集群操作", "Cluster action"),
        title: t("确认执行集群操作？", "Confirm cluster action?"),
        confirm: t("确认执行", "Confirm"),
        pending: t("处理中…", "Processing…"),
      };

  return (
    <div
      className="modal-backdrop job-lifecycle-backdrop"
      onMouseDown={(event) => event.target === event.currentTarget && !pending && onClose()}
    >
      <section
        className="modal job-lifecycle-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="cluster-action-title"
      >
        <div className="job-lifecycle-head cluster-action-confirm-head">
          <div>
            <span className="eyebrow">{text.eyebrow}</span>
            <h2 id="cluster-action-title">{text.title}</h2>
          </div>
          <button className="icon-button" onClick={onClose} disabled={pending} aria-label={t("关闭", "Close")}>
            ×
          </button>
        </div>
        <div className="job-lifecycle-body">
          <p>{description[zh ? 0 : 1]}</p>
          <div className="delete-job-target">
            <span>{t("目标集群", "Target cluster")}</span>
            <strong>{cluster.name}</strong>
          </div>
          {error && (
            <div className="delete-job-error" role="alert">
              {error}
            </div>
          )}
        </div>
        <div className="job-lifecycle-actions">
          <button className="secondary-button" onClick={onClose} disabled={pending}>
            {t("取消", "Cancel")}
          </button>
          <button
            className={danger ? "danger-button" : "primary-button"}
            onClick={() => void onConfirm()}
            disabled={pending}
          >
            {pending ? text.pending : text.confirm}
          </button>
        </div>
      </section>
    </div>
  );
}
