import { CheckCircle2, Circle, X } from "lucide-react";
import type { NodeOperation } from "../api";
import { bilingual } from "../i18n";
import { removalFailureMessage, removalStageLabel, removalStages, removalStuckState } from "../lib/nodeRemoval";
import { formatDuration } from "../lib/format";
import { entryOutcome, type RemovalOutcome } from "./removalEntries";
import type { RemovalEntry } from "./removalProgressContext";

export function RemovalStageStepper({
  done, active = false, iconSize, className, zh,
}: {
  done: number;
  active?: boolean;
  iconSize: number;
  className?: string;
  zh: boolean;
}) {
  const stageClass = (index: number) => {
    if (index < done) return "is-done";
    return active && index === done ? "is-current" : "";
  };
  return (
    <ol className={className}>
      {removalStages.map((stage, index) => (
        <li className={stageClass(index)} key={stage}>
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
  const outcome = entryOutcome(entry);
  return (
    <>
      <div className="removal-drawer-scrim" onClick={onClose} />
      <aside className="removal-operation-drawer" role="dialog" aria-modal="true" aria-labelledby="removal-operation-title">
        <header>
          <div>
            <span className="eyebrow">{t("删除节点", "Remove node")}</span>
            <h2 id="removal-operation-title">{t(`删除 ${entry.nodeName}`, `Remove ${entry.nodeName}`)}</h2>
            <div className="removal-drawer-meta">
              <span className={`removal-pill ${outcome}`}>{operation?.status?.phase ?? "Pending"}</span>
              {operation && <code>{operation.metadata.name}</code>}
              <span>{entry.clusterID}</span>
            </div>
          </div>
          <button className="icon-button" type="button" aria-label={t("关闭", "Close")} onClick={onClose}>
            <X size={17} />
          </button>
        </header>
        <RemovalOperationDetails operation={operation} outcome={outcome} zh={zh} />
        <footer>
          <button className="secondary-button" type="button" onClick={onClose}>{t("关闭", "Close")}</button>
          {outcome === "failed" && <button className="secondary-button" type="button" onClick={onRetry}>{t("重试", "Retry")}</button>}
          {outcome !== "active" && <button className="secondary-button" type="button" onClick={onDismiss}>{t("移除记录", "Dismiss")}</button>}
        </footer>
      </aside>
    </>
  );
}

// The stage it is at, whether it is stuck there or why it stopped, and what the server recorded on the way.
function RemovalOperationDetails({ operation, outcome, zh }: {
  operation?: NodeOperation;
  outcome: RemovalOutcome;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const { done, stuck, noProgressMs, currentLabel, completedLabel } = removalStuckState(operation, zh);
  const noProgress = formatDuration(noProgressMs / 1000, zh, 2);
  const conditions = operation?.status?.conditions ?? [];
  const powerOff = operation?.metadata.annotations?.["station.rlark.io/power-off"];
  return (
    <div className="removal-drawer-body">
      <div className="removal-drawer-summary">
        <small>{t("当前阶段", "Current stage")}</small>
        <strong>{currentLabel}</strong>
      </div>
      {stuck && (
        <div className="removal-stuck-callout" role="status">
          <strong>{t(`长时间无进展 · 已 ${noProgress}`, `No progress for ${noProgress}`)}</strong>
          <span>
            {t(
              `最后完成阶段：${completedLabel}。成员集群或机器可能不可达；操作仍在服务端等待。`,
              `Last completed stage: ${completedLabel}. The member cluster or machine may be unreachable. The operation is still waiting on the server.`,
            )}
          </span>
        </div>
      )}
      <RemovalStageStepper done={done} active={outcome === "active"} iconSize={16} className="removal-drawer-stepper" zh={zh} />
      {operation && outcome === "failed" && (
        <div className="removal-condition error" role="alert">
          <strong>{conditions.find((item) => item.type === "Progressing")?.reason ?? operation.status?.phase}</strong>
          <span>{removalFailureMessage(operation)}</span>
        </div>
      )}
      {conditions.map((item) => (
        <div className="removal-condition" key={`${item.type}-${item.lastTransitionTime ?? ""}`}>
          <strong>{[item.type, item.status, item.reason].filter(Boolean).join(" · ")}</strong>
          {item.message && <span>{item.message}</span>}
        </div>
      ))}
      {powerOff && (
        <div className="removal-power-note">
          <small>{t("下电记录", "Power-off result")}</small>
          <span>{powerOff}</span>
        </div>
      )}
    </div>
  );
}
