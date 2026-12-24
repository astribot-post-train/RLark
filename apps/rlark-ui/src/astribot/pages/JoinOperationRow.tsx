import { ChevronDown } from "lucide-react";
import { nodeAdmissionsApi } from "../joiningApi";
import { StatusPill } from "../components/StatusPill";
import { bilingual, type ZhEn } from "../i18n";
import {
  operationStatusLabels,
  type JoinOperation,
  type OperationStatus,
  type StageState,
} from "../lib/joinOperations";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";

const statusTones: Record<OperationStatus, string> = {
  success: "status-online",
  failed: "status-failed",
  running: "status-pending",
  waiting: "status-pending",
};

const sourceLabels: Record<JoinOperation["source"], ZhEn> = {
  batch: ["批量", "Batch"],
  ssh: ["SSH", "SSH"],
  code: ["入网码", "Join code"],
};

const stageMeta: Record<StageState, { icon: string; label: ZhEn }> = {
  done: { icon: "✓", label: ["完成", "Done"] },
  failed: { icon: "!", label: ["失败", "Failed"] },
  running: { icon: "•", label: ["进行中", "Running"] },
  pending: { icon: "", label: ["", ""] },
};

export type OperationActions = {
  clusterID: string;
  // An action of the rail runs: no other can be started.
  busy: boolean;
  runAction: (action: () => Promise<unknown>) => Promise<void>;
  refresh: () => Promise<void>;
  onOpenSSH: (name: string) => void;
  onOpenMachines: () => void;
  onReissue: (issued: IssuedNodeAdmission) => void;
};

function OperationButtons({
  item,
  zh,
  actions: { clusterID, busy, runAction, refresh, onOpenSSH, onOpenMachines, onReissue },
}: {
  item: JoinOperation;
  zh: boolean;
  actions: OperationActions;
}) {
  const t = bilingual(zh);
  const { name, source, status, sshRecord, clear } = item;
  const failed = status === "failed";
  const byCode = source === "code";
  const waiting = status === "waiting";
  const button = "table-action-button";
  return (
    <>
      {source === "batch" && failed && (
        <button type="button" className={button} onClick={onOpenMachines}>
          {t("到机器列表", "Open machines")}
        </button>
      )}
      {sshRecord && failed && (
        <button type="button" className={button} onClick={() => onOpenSSH(sshRecord)}>
          {t("打开重试记录", "Open retry record")}
        </button>
      )}
      {byCode && (waiting || failed) && (
        <button
          type="button"
          className={button}
          disabled={busy}
          onClick={() => void runAction(() => nodeAdmissionsApi.reissue(name, clusterID).then(onReissue))}
        >
          {t("重发入网码", "Reissue code")}
        </button>
      )}
      {clear && (
        <button
          type="button"
          className={`${button} danger`}
          disabled={busy}
          onClick={() => void runAction(() => clear().then(refresh))}
        >
          {t("清除记录", "Clear record")}
        </button>
      )}
      {byCode && waiting && (
        <button
          type="button"
          className={`${button} danger`}
          disabled={busy}
          onClick={() => void runAction(() => nodeAdmissionsApi.revoke(name, clusterID).then(refresh))}
        >
          {t("作废", "Revoke")}
        </button>
      )}
    </>
  );
}

function OperationStages({ stages, zh }: { stages: JoinOperation["detail"]; zh: boolean }) {
  return (
    <ol className="join-operation-stages">
      {stages.map((stage, index) => (
        <li className={`is-${stage.state}`} key={`${stage.label}-${index}`}>
          <span>{stageMeta[stage.state].icon}</span>
          <strong>{stage.label}</strong>
          <small>{bilingual(zh)(...stageMeta[stage.state].label)}</small>
        </li>
      ))}
    </ol>
  );
}

export function JoinOperationRow({
  item,
  open,
  zh,
  actions,
  onToggle,
}: {
  item: JoinOperation;
  // Its stages are shown.
  open: boolean;
  zh: boolean;
  actions: OperationActions;
  onToggle: () => void;
}) {
  const t = bilingual(zh);
  const progress = `${item.number}/${item.total}`;
  return (
    <article className={`join-operation is-${item.status}`}>
      <div className="join-operation-title">
        <strong title={item.name}>{item.name}</strong>
        <StatusPill tone={statusTones[item.status]}>{t(...operationStatusLabels[item.status])}</StatusPill>
      </div>
      <div className="join-operation-meta">
        <span className="join-source">{t(...sourceLabels[item.source])}</span>
        <span>{item.step}</span>
      </div>
      {item.total > 0 && (
        <div className="join-operation-progress">
          <span>{progress}</span>
          <progress value={item.number} max={item.total} aria-label={progress} />
        </div>
      )}
      {item.reason && <p className="join-operation-reason">{item.reason}</p>}
      <div className="join-operation-actions">
        <small>{t("提交于", "Started")} {item.updated}</small>
        <OperationButtons item={item} zh={zh} actions={actions} />
        {item.total > 0 && (
          <button type="button" className="table-action-button" aria-expanded={open} onClick={onToggle}>
            {open ? t("收起", "Hide") : t("阶段", "Stages")}
            <ChevronDown size={13} />
          </button>
        )}
      </div>
      {open && <OperationStages stages={item.detail} zh={zh} />}
    </article>
  );
}
