import { CheckCircle2, Circle, X } from "lucide-react";
import { bilingual } from "../i18n";
import type { RemovalEntry } from "./removalProgressContext";
import {
  durationLabel, removalFailureMessage, removalIsActive, removalOutcome, removalStageLabel, removalStages, removalStuckState,
} from "../lib/nodeRemoval";

export function RemovalStageStepper({
  done, active = false, iconSize, className, zh,
}: {
  done: number;
  active?: boolean;
  iconSize: number;
  className?: string;
  zh: boolean;
}) {
  return (
    <ol className={className}>
      {removalStages.map((stage, index) => (
        <li className={index < done ? "is-done" : index === done && active ? "is-current" : ""} key={stage}>
          {index < done ? <CheckCircle2 size={iconSize} /> : <Circle size={iconSize} />}
          <span>{removalStageLabel(stage, zh)}</span>
        </li>
      ))}
    </ol>
  );
}

// Shows the server-owned details of one node removal operation.
export function RemovalOperationDrawer({ entry, onClose, onRetry, onDismiss, zh }: {
  entry: RemovalEntry;
  onClose: () => void;
  onRetry: () => void;
  onDismiss: () => void;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const operation = entry.operation;
  const phase = operation?.status?.phase ?? "Pending";
  const active = !operation || removalIsActive(operation);
  const failed = operation ? removalOutcome(operation) === "failed" : false;
  const { done, stuck, noProgressMs, currentLabel, completedLabel } = removalStuckState(operation, zh);
  const condition = operation?.status?.conditions ?? [];
  return (
    <>
      <div className="removal-drawer-scrim" onClick={onClose} />
      <aside className="removal-operation-drawer" role="dialog" aria-modal="true" aria-labelledby="removal-operation-title">
        <header>
          <div>
            <span className="eyebrow">{t("删除节点", "Remove node")}</span>
            <h2 id="removal-operation-title">{t(`删除 ${entry.nodeName}`, `Remove ${entry.nodeName}`)}</h2>
            <div className="removal-drawer-meta">
              <span className={`removal-pill ${failed ? "failed" : phase === "Succeeded" ? "succeeded" : "active"}`}>{phase}</span>
              {operation?.metadata.name && <code>{operation.metadata.name}</code>}
              <span>{entry.clusterID}</span>
            </div>
          </div>
          <button className="icon-button" type="button" aria-label={t("关闭", "Close")} onClick={onClose}>
            <X size={17} />
          </button>
        </header>
        <div className="removal-drawer-body">
          <div className="removal-drawer-summary">
            <small>{t("当前阶段", "Current stage")}</small>
            <strong>{currentLabel}</strong>
          </div>
          {stuck && (
            <div className="removal-stuck-callout" role="status">
              <strong>{t(`长时间无进展 · 已 ${durationLabel(noProgressMs, true)}`, `No progress for ${durationLabel(noProgressMs, false)}`)}</strong>
              <span>
                {t(
                  `最后完成阶段：${completedLabel}。成员集群或机器可能不可达；操作仍在服务端等待。`,
                  `Last completed stage: ${completedLabel}. The member cluster or machine may be unreachable. The operation is still waiting on the server.`,
                )}
              </span>
            </div>
          )}
          <RemovalStageStepper done={done} active={active} iconSize={16} className="removal-drawer-stepper" zh={zh} />
          {entry.error && <div className="removal-condition error" role="alert">{entry.error}</div>}
          {failed && operation && (
            <div className="removal-condition error" role="alert">
              <strong>{condition.find((item) => item.type === "Progressing")?.reason ?? phase}</strong>
              <span>{removalFailureMessage(operation)}</span>
            </div>
          )}
          {condition.map((item) => (
            <div className="removal-condition" key={`${item.type}-${item.lastTransitionTime ?? ""}`}>
              <strong>{item.type} · {item.status}{item.reason ? ` · ${item.reason}` : ""}</strong>
              {item.message && <span>{item.message}</span>}
            </div>
          ))}
          {operation?.metadata.annotations?.["station.rlark.io/power-off"] && (
            <div className="removal-power-note">
              <small>{t("下电记录", "Power-off result")}</small>
              <span>{operation.metadata.annotations["station.rlark.io/power-off"]}</span>
            </div>
          )}
        </div>
        <footer>
          <button className="secondary-button" type="button" onClick={onClose}>{t("关闭", "Close")}</button>
          {failed && <button className="secondary-button" type="button" onClick={onRetry}>{t("重试", "Retry")}</button>}
          {!active && <button className="secondary-button" type="button" onClick={onDismiss}>{t("移除记录", "Dismiss")}</button>}
        </footer>
      </aside>
    </>
  );
}
