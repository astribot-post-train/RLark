import { stationsApi } from "../api.js";
import type { Lang } from "../../i18n.js";
import type { ZhEn } from "../i18n.js";
import { machinesApi } from "../joiningApi.js";
import { seenTime } from "./format.js";
import type { Machine } from "./machine.js";
import { machineJoinProgress, machineJoinSteps, type MachineJoinRow } from "./machineJoin.js";
import { isJoinOf } from "./machineSelection.js";
import { joinStageLabel, nodeJoinView, type NodeJoin } from "./nodeJoin.js";
import { randomUUID } from "./randomUUID.js";
import type { NodeAdmission } from "./siteNodeDisplay.js";
import type { StageState as RecordedState } from "./stages.js";

export type OperationStatus = "running" | "failed" | "waiting" | "success";
export type StageState = "done" | "running" | "failed" | "pending";

export type JoinOperation = {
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
  // The NodeJoin of a join over SSH, whose record holds the retry.
  sshRecord?: string;
  // A failed record RLark can clear: a stopped batch join is withdrawn, an expired code's name is removed.
  clear?: () => Promise<unknown>;
};

export const operationStatusLabels: Record<OperationStatus, ZhEn> = {
  running: ["进行中", "Running"],
  failed: ["失败", "Failed"],
  waiting: ["待使用", "Waiting"],
  success: ["已加入", "Joined"],
};

const statusPriority: Record<OperationStatus, number> = {
  running: 0,
  failed: 1,
  waiting: 2,
  success: 3,
};

const joinedLabel = { zh: "入网完成", en: "Joined" };

// What RLark sees of a join by code: the installer on the machine reports no stage of its own.
const codeSteps = [
  { zh: "兑换入网码", en: "Code redeemed" },
  { zh: "安装", en: "Install" },
  joinedLabel,
];

// What each state of a code shows: its status, where the join is, and how many of codeSteps that is.
const codeStates = {
  Pending: {
    status: "waiting",
    step: { zh: "等待机器使用入网码", en: "Waiting for the machine to use the code" },
    number: 0,
  },
  Expired: {
    status: "failed",
    step: { zh: "入网码已过期或被作废", en: "Join code expired or revoked" },
    number: 0,
  },
  Redeemed: {
    status: "running",
    step: { zh: "已兑换，正在安装", en: "Redeemed, installing" },
    number: 2,
  },
  Stopped: { status: "failed", step: { zh: "入网停住", en: "Join stopped" }, number: 2 },
  Joined: { status: "success", step: joinedLabel, number: codeSteps.length },
} as const;

const sshStageStates: Record<RecordedState, StageState> = {
  Pending: "pending",
  Running: "running",
  Failed: "failed",
  Done: "done",
  Skipped: "done",
};

function stageStates(labels: string[], activeIndex: number, status: OperationStatus): JoinOperation["detail"] {
  const stateOf = (index: number): StageState => {
    if (status === "success" || index < activeIndex) return "done";
    return index > activeIndex || status === "waiting" ? "pending" : status;
  };
  return labels.map((label, index) => ({ label, state: stateOf(index) }));
}

const startedAt = (time: string | undefined, now: number) => ({
  at: time ? Date.parse(time) : 0,
  updated: seenTime(time, now),
});

const batchStatus = { joined: "success", failed: "failed", running: "running" } as const;

function batchOperation(row: MachineJoinRow, now: number, lang: Lang): JoinOperation {
  const { machine, done = 0 } = row;
  const status = batchStatus[row.state];
  const total = row.done === undefined ? 0 : machineJoinSteps.length;
  const steps = machineJoinSteps.map((step) => step[lang]);
  return {
    key: `batch:${machine.name}`,
    name: machine.node_name || machine.serial || machine.name,
    source: "batch",
    status,
    step: row.text,
    number: status === "success" ? total : Math.min(done + 1, total),
    total,
    ...startedAt(machine.requested_at, now),
    reason: status === "failed" ? row.text : "",
    detail: total ? stageStates(steps, Math.min(done, total - 1), status) : [],
    clear: status === "failed" ? () => machinesApi.withdraw(machine.name) : undefined,
  };
}

const sshStatus = { Succeeded: "success", Failed: "failed", Running: "running" } as const;

function sshOperation(join: NodeJoin, now: number, lang: Lang): JoinOperation {
  const { stages, phase } = nodeJoinView(join, lang);
  const status = sshStatus[phase];
  const joined = status === "success";
  const stage = join.status?.stage ?? "";
  const stageNumber = Math.max(1, stages.findIndex(({ name }) => name === stage) + 1);
  return {
    key: `ssh:${join.metadata.name}`,
    name: join.spec.nodeName || join.spec.machine.address,
    source: "ssh",
    status,
    step: joined ? joinedLabel[lang] : joinStageLabel(stage, lang),
    number: joined ? stages.length : stageNumber,
    total: stages.length,
    ...startedAt(join.metadata.creationTimestamp, now),
    reason: stages.find(({ state }) => state === "Failed")?.message ?? "",
    detail: stages.map(({ label, state }) => ({ label, state: sshStageStates[state] })),
    sshRecord: join.metadata.name,
  };
}

function codeOperation(admission: NodeAdmission, clusterID: string, now: number, lang: Lang): JoinOperation {
  const stopped = admission.state === "Redeemed" && admission.stuck;
  const { status, step, number } = codeStates[stopped ? "Stopped" : admission.state];
  const expired = admission.state === "Expired";
  return {
    key: `code:${admission.cluster_id}:${admission.node_name}`,
    name: admission.node_name,
    source: "code",
    status,
    step: step[lang],
    number,
    total: codeSteps.length,
    ...startedAt(admission.issued_at, now),
    reason: status === "failed" ? (admission.reason ?? step[lang]) : "",
    detail: stageStates(codeSteps.map((codeStep) => codeStep[lang]), number - 1, status),
    // An expired code may be a reissued one of a node that runs: only a record without a node is cleared.
    clear: expired
      ? () => stationsApi.clearNodeRecord(clusterID, admission.node_name, `clear-${randomUUID()}`)
      : undefined,
  };
}

// Every join RLark knows of in the cluster: the batch's, those over SSH and those by code.
export function joinOperations(
  { machines, sshJoins, admissions }: { machines: Machine[]; sshJoins: NodeJoin[]; admissions: NodeAdmission[] },
  clusterID: string,
  zh: boolean,
): JoinOperation[] {
  const now = Date.now();
  const lang = zh ? "zh" : "en";
  // A scanned server or a code used over SSH is shown by its NodeJoin alone.
  const overSSH = ({ machine }: MachineJoinRow) => sshJoins.some((join) => isJoinOf(join, machine));
  return [
    ...machineJoinProgress(machines, clusterID, now, zh)
      .rows.filter((row) => !overSSH(row))
      .map((row) => batchOperation(row, now, lang)),
    ...sshJoins.map((join) => sshOperation(join, now, lang)),
    ...admissions
      .filter((admission) => !admission.ssh_login)
      .map((admission) => codeOperation(admission, clusterID, now, lang)),
  ];
}

// The joins under way, by status, and the finished ones: the newest first, and only the newest of a name.
export function splitJoinOperations(items: JoinOperation[]) {
  const active = items
    .filter((item) => item.status !== "success")
    .sort((a, b) => statusPriority[a.status] - statusPriority[b.status] || a.name.localeCompare(b.name));
  const joined = items.filter((item) => item.status === "success").sort((a, b) => b.at - a.at);
  const newest = new Map<string, JoinOperation>();
  for (const item of joined) if (!newest.has(item.name)) newest.set(item.name, item);
  return { active, history: [...newest.values()] };
}
