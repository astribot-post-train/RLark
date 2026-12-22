import { useCallback, useState } from "react";
import { ChevronDown, RefreshCw } from "lucide-react";
import { machinesApi, nodeAdmissionsApi, nodeJoinsApi, selfHealApi } from "../api";
import { useAutoRefresh } from "../../hooks";
import { useAction } from "../components/useAction";
import { joinStageLabel, nodeJoinView, type NodeJoin } from "../lib/nodeJoin";
import { machineJoinProgress, machineJoinSteps } from "../lib/machineJoin";
import {type IssuedNodeAdmission, type NodeAdmission} from "../lib/siteNodeDisplay";
import { type Machine, seenTime } from "../lib/machine.js";
import { randomUUID } from "../lib/randomUUID";

type OperationStatus = "running" | "failed" | "waiting" | "success";
type StageState = "done" | "running" | "failed" | "pending";

type OperationItem = {
  key: string;
  name: string;
  source: "batch" | "ssh" | "code";
  status: OperationStatus;
  step: string;
  number: number;
  // 0: its stages are not counted, step says where it is.
  total: number;
  at: number;
  updated: string;
  reason: string;
  detail: Array<{ label: string; state: StageState }>;
  // A failed record RLark can clear: a stopped batch join is withdrawn, an expired code's name is removed.
  clear?: () => Promise<unknown>;
};

const statusPriority: Record<OperationStatus, number> = {
  running: 0,
  failed: 1,
  waiting: 2,
  success: 3,
};

const statusLabels: Record<OperationStatus, readonly [string, string]> = {
  running: ["进行中", "Running"],
  failed: ["失败", "Failed"],
  waiting: ["待使用", "Waiting"],
  success: ["已加入", "Joined"],
};

const statusTones: Record<OperationStatus, string> = {
  success: "status-online",
  failed: "status-failed",
  running: "status-pending",
  waiting: "status-pending",
};

const sourceLabels = {
  batch: ["批量", "Batch"],
  ssh: ["SSH", "SSH"],
  code: ["入网码", "Join code"],
} as const;

const stageMeta: Record<StageState, { icon: string; label: readonly [string, string] }> = {
  done: { icon: "✓", label: ["完成", "Done"] },
  failed: { icon: "!", label: ["失败", "Failed"] },
  running: { icon: "•", label: ["进行中", "Running"] },
  pending: { icon: "", label: ["", ""] },
};

// What RLark sees of a join by code: the installer on the machine reports no stage of its own.
const codeSteps = [
  { zh: "兑换入网码", en: "Code redeemed" },
  { zh: "安装", en: "Install" },
  { zh: "入网完成", en: "Joined" },
];

function stageStates(
  labels: string[],
  activeIndex: number,
  status: OperationStatus,
): Array<{ label: string; state: StageState }> {
  return labels.map((label, index) => ({
    label,
    state:
      status === "success" || index < activeIndex
        ? "done"
        : index === activeIndex && status === "running"
          ? "running"
          : index === activeIndex && status === "failed"
            ? "failed"
            : "pending",
  }));
}

export function JoinOperationRail({
  zh,
  clusterID,
  onOpenSSH,
  onOpenMachines,
  onReissue,
}: {
  zh: boolean;
  clusterID: string;
  onOpenSSH: (name: string) => void;
  onOpenMachines: () => void;
  onReissue: (issued: IssuedNodeAdmission) => void;
}) {
  const [machines, setMachines] = useState<Machine[]>([]);
  const [sshJoins, setSSHJoins] = useState<NodeJoin[]>([]);
  const [admissions, setAdmissions] = useState<NodeAdmission[]>([]);
  const [open, setOpen] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [loaded, setLoaded] = useState(false);
  const { pending: actionPending, error: actionError, run: runAction } = useAction();

  const lang = zh ? "zh" : "en";
  const langIdx = zh ? 0 : 1;
  const joinedLabel = zh ? "入网完成" : "Joined";
  const waitingCodeLabel = zh ? "等待机器使用入网码" : "Waiting for the machine to use the code";
  const expiredCodeLabel = zh ? "入网码已过期或被作废" : "Join code expired or revoked";
  const redeemedLabel = zh ? "已兑换，正在安装" : "Redeemed, installing";
  const stoppedLabel = zh ? "入网停住" : "Join stopped";

  const refresh = useCallback(async () => {
    const [machineResult, sshResult, admissionResult] = await Promise.allSettled([
      machinesApi.list(),
      clusterID ? nodeJoinsApi.list(clusterID) : Promise.resolve([]),
      clusterID ? nodeAdmissionsApi.list(clusterID) : Promise.resolve({ items: [] }),
    ]);
    if (machineResult.status === "fulfilled") setMachines(machineResult.value.items);
    if (sshResult.status === "fulfilled") setSSHJoins(sshResult.value);
    if (admissionResult.status === "fulfilled") setAdmissions(admissionResult.value.items);
    const failed = [machineResult, sshResult, admissionResult].find((r) => r.status === "rejected");
    setError(failed?.status === "rejected" ? (failed.reason as Error).message : "");
    setLoaded(true);
  }, [clusterID]);
  useAutoRefresh(refresh, 3000, [clusterID]);

  const now = Date.now();
  const machineProgress = machineJoinProgress(machines, clusterID, now, zh);
  const items: OperationItem[] = machineProgress.rows.map((row) => {
    const total = row.done === undefined ? 0 : machineJoinSteps.length;
    const done = row.done ?? 0;
    const status: OperationStatus =
      row.state === "joined" ? "success" : row.state === "failed" ? "failed" : "running";
    const stepIndex = Math.min(done, total - 1);
    // A scanned server joins over SSH: it is cleared from its SSH record.
    const overSSH = sshJoins.some((join) => join.metadata?.name === row.machine.operation);
    return {
      key: `batch:${row.machine.name}`,
      name: row.machine.node_name || row.machine.serial || row.machine.name,
      source: "batch",
      status,
      step: row.text,
      number: status === "success" ? total : Math.min(done + 1, total),
      total,
      at: row.machine.requested_at ? Date.parse(row.machine.requested_at) : 0,
      updated: row.machine.requested_at ? seenTime(row.machine.requested_at, now) : "—",
      reason: status === "failed" ? row.text : "",
      detail: total ? stageStates(machineJoinSteps.map((s) => s[lang]), stepIndex, status) : [],
      clear: status === "failed" && !overSSH ? () => machinesApi.withdraw(row.machine.name) : undefined,
    };
  });

  for (const join of sshJoins) {
    const view = nodeJoinView(join, lang);
    const total = view.stages.length;
    const current = view.stages.findIndex((stage) => stage.name === join.status?.stage);
    const status: OperationStatus =
      join.status?.phase === "Succeeded"
        ? "success"
        : join.status?.phase === "Failed"
          ? "failed"
          : "running";
    items.push({
      key: `ssh:${join.metadata?.name}`,
      name: join.spec.nodeName || join.spec.machine.address,
      source: "ssh",
      status,
      step: status === "success" ? joinedLabel : joinStageLabel(join.status?.stage ?? "", lang),
      number: status === "success" ? total : Math.max(1, current + 1),
      total,
      at: join.metadata?.creationTimestamp ? Date.parse(join.metadata.creationTimestamp) : 0,
      updated: join.metadata?.creationTimestamp ? seenTime(join.metadata.creationTimestamp, now) : "—",
      reason: view.stages.find((stage) => stage.state === "Failed")?.message ?? "",
      detail: view.stages.map((stage) => ({
        label: stage.label,
        state:
          stage.state === "Done" || stage.state === "Skipped"
            ? "done"
            : stage.state === "Failed"
              ? "failed"
              : stage.state === "Running"
                ? "running"
                : "pending",
      })),
    });
  }

  for (const admission of admissions) {
    if (admission.ssh_login) continue;
    if (!["Pending", "Redeemed", "Joined", "Expired"].includes(admission.state)) continue;
    const waiting = admission.state === "Pending";
    const success = admission.state === "Joined";
    const expired = admission.state === "Expired";
    const total = codeSteps.length;
    const number = success ? total : waiting || expired ? 0 : 2;
    const status: OperationStatus = waiting
      ? "waiting"
      : success
        ? "success"
        : expired || admission.stuck
          ? "failed"
          : "running";
    items.push({
      key: `code:${admission.cluster_id}:${admission.node_name}`,
      name: admission.node_name,
      source: "code",
      status,
      step: waiting
        ? waitingCodeLabel
        : success
          ? joinedLabel
          : expired
            ? expiredCodeLabel
            : admission.stuck
              ? stoppedLabel
              : redeemedLabel,
      number,
      total,
      at: admission.issued_at ? Date.parse(admission.issued_at) || 0 : 0,
      updated: seenTime(admission.issued_at, now),
      reason:
        status === "failed"
          ? admission.reason ?? (expired ? expiredCodeLabel : stoppedLabel)
          : "",
      detail: stageStates(codeSteps.map((s) => s[lang]), number - 1, status),
      // An expired code may be a reissued one of a node that runs: only a record without a node is cleared.
      clear: expired ? () => selfHealApi.clearNodeRecord(clusterID, admission.node_name, `clear-${randomUUID()}`) : undefined,
    });
  }

  const active = items
    .filter((item) => item.status !== "success")
    .sort((a, b) => statusPriority[a.status] - statusPriority[b.status] || a.name.localeCompare(b.name));
  const seenNames = new Set<string>();
  const history = items
    .filter((item) => item.status === "success")
    .sort((a, b) => b.at - a.at)
    .filter((item) => {
      if (seenNames.has(item.name)) return false;
      seenNames.add(item.name);
      return true;
    });

  const activeCount = (status: Exclude<OperationStatus, "success">) =>
    active.filter((item) => item.status === status).length;
  const toggle = (key: string) =>
    setOpen((cur) => (cur.includes(key) ? cur.filter((item) => item !== key) : [...cur, key]));

  const renderItem = (item: OperationItem) => (
    <article key={item.key} className={`join-operation is-${item.status}`}>
      <div className="join-operation-title">
        <strong title={item.name}>{item.name}</strong>
        <span className={`status ${statusTones[item.status]}`}>
          <i />
          {statusLabels[item.status][langIdx]}
        </span>
      </div>
      <div className="join-operation-meta">
        <span className="join-source">{sourceLabels[item.source][langIdx]}</span>
        <span>{item.step}</span>
      </div>
      {item.total > 0 && (
        <div className="join-operation-progress">
          <span>{item.number}/{item.total}</span>
          <progress value={item.number} max={item.total} aria-label={`${item.number}/${item.total}`} />
        </div>
      )}
      {item.reason && <p className="join-operation-reason">{item.reason}</p>}
      <div className="join-operation-actions">
        <small>{zh ? "提交于" : "Started"} {item.updated}</small>
        {item.source === "batch" && item.status === "failed" && (
          <button type="button" className="table-action-button" onClick={onOpenMachines}>
            {zh ? "到机器列表" : "Open machines"}
          </button>
        )}
        {item.source === "ssh" && item.status === "failed" && (
          <button type="button" className="table-action-button" onClick={() => onOpenSSH(item.key.slice(4))}>
            {zh ? "打开重试记录" : "Open retry record"}
          </button>
        )}
        {item.source === "code" && (item.status === "waiting" || item.status === "failed") && (
          <button
            type="button"
            className="table-action-button"
            disabled={actionPending}
            onClick={() => void runAction(() => nodeAdmissionsApi.reissue(item.name, clusterID).then(onReissue))}
          >
            {zh ? "重发入网码" : "Reissue code"}
          </button>
        )}
        {item.clear && (
          <button
            type="button"
            className="table-action-button danger"
            disabled={actionPending}
            onClick={() => void runAction(() => item.clear!().then(refresh))}
          >
            {zh ? "清除记录" : "Clear record"}
          </button>
        )}
        {item.source === "code" && item.status === "waiting" && (
          <button
            type="button"
            className="table-action-button danger"
            disabled={actionPending}
            onClick={() => void runAction(() => nodeAdmissionsApi.revoke(item.name, clusterID).then(refresh))}
          >
            {zh ? "作废" : "Revoke"}
          </button>
        )}
        {item.total > 0 && (
          <button
            type="button"
            className="table-action-button"
            aria-expanded={open.includes(item.key)}
            onClick={() => toggle(item.key)}
          >
            {open.includes(item.key) ? (zh ? "收起" : "Hide") : zh ? "阶段" : "Stages"}
            <ChevronDown size={13} />
          </button>
        )}
      </div>
      {open.includes(item.key) && (
        <ol className="join-operation-stages">
          {item.detail.map((stage, index) => (
            <li className={`is-${stage.state}`} key={`${stage.label}-${index}`}>
              <span>{stageMeta[stage.state].icon}</span>
              <strong>{stage.label}</strong>
              <small>{stageMeta[stage.state].label[langIdx]}</small>
            </li>
          ))}
        </ol>
      )}
    </article>
  );

  return (
    <section className="table-panel join-rail" aria-labelledby="join-rail-title" aria-busy={!loaded}>
      <header className="join-rail-head">
        <div>
          <h2 id="join-rail-title">{zh ? "入网操作" : "Join operations"}</h2>
          <p>{zh ? "操作在服务端继续，离开页面不会中断。" : "Operations continue on the server when you leave."}</p>
        </div>
        <button
          type="button"
          className="icon-button"
          onClick={() => void refresh()}
          aria-label={zh ? "刷新操作" : "Refresh operations"}
        >
          <RefreshCw size={15} />
        </button>
      </header>
      {active.length > 0 && (
        <div className="join-rail-summary" aria-live="polite">
          {(["running", "failed", "waiting"] as const).map((status) => {
            const count = activeCount(status);
            return count > 0 ? (
              <span key={status} className={`join-rail-chip is-${status}`}>
                {statusLabels[status][langIdx]} {count}
              </span>
            ) : null;
          })}
        </div>
      )}
      {error && (
        <div className="cert-error" role="alert">
          {zh ? `操作记录读取失败：${error}` : `Could not load operations: ${error}`}
        </div>
      )}
      {actionError && (
        <div className="cert-error" role="alert">
          {zh ? `操作失败：${actionError}` : `Action failed: ${actionError}`}
        </div>
      )}
      {active.length > 0 && <div className="join-rail-list">{active.map(renderItem)}</div>}
      {!active.length && history.length > 0 && loaded && !error && (
        <p className="join-rail-empty">{zh ? "没有正在进行的入网" : "No join in progress"}</p>
      )}
      {history.length > 0 && (
        <details className="join-rail-history astribot-disclosure">
          <summary>
            <span>{zh ? `已加入 ${history.length}` : `${history.length} joined`}</span>
            <ChevronDown className="astribot-disclosure-chevron" size={14} />
          </summary>
          <div className="join-rail-list">{history.map(renderItem)}</div>
        </details>
      )}
      {!active.length && !history.length && loaded && !error && (
        <p className="join-rail-empty">{zh ? "暂无入网操作" : "No join operations yet"}</p>
      )}
    </section>
  );
}
