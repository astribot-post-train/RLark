import { ChevronDown, ChevronUp, CircleX, LoaderCircle, X } from "lucide-react";
import { bilingual } from "../i18n";
import { durationLabel, removalStageProgress, removalStages, removalStuckState } from "../lib/nodeRemoval";
import { entryOutcome } from "./removalEntries";
import { RemovalStageStepper } from "./RemovalOperationDrawer";
import type { RemovalEntry, RemovalNotification } from "./removalProgressContext";

function elapsed(startedAt: number): string {
  const seconds = Math.max(0, Math.floor((Date.now() - startedAt) / 1000));
  return seconds < 60 ? `${seconds}s` : `${Math.floor(seconds / 60)}m${String(seconds % 60).padStart(2, "0")}s`;
}

// How a removal ended, or why one was not submitted.
export function RemovalToast({ toast, hasTaskCard, zh, onView, onRetry, onDismiss }: {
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
export function RemovalTaskCard({ entry, collapsed, onToggle, onOpen, zh }: {
  entry: RemovalEntry;
  collapsed: boolean;
  onToggle: () => void;
  onOpen: () => void;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const { operation, nodeName } = entry;
  const { stage, currentLabel, completedLabel, done, stuck, noProgressMs } = removalStuckState(operation, zh);
  const failed = entryOutcome(entry) !== "active";
  return (
    <section className={`removal-task-card${collapsed ? " is-collapsed" : ""}`} aria-label={t("节点删除任务", "Node removal task")}>
      <header>
        <span className="removal-task-icon">
          {failed ? <CircleX size={17} /> : <LoaderCircle size={17} />}
        </span>
        <div>
          <strong>{failed ? t(`${nodeName} 删除失败`, `${nodeName} removal failed`) : t(`正在删除 ${nodeName}`, `Removing ${nodeName}`)}</strong>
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
