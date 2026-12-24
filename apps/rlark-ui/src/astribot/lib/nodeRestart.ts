// A whole-machine restart is asked for with the Node label rlark.io/restart-request, valued with the request's own id;
// the robot's node tuner runs each value once, under its own guards (node profile, emergency stop, its wave). What became
// of it is the annotation rlark.io/restart-request-state. The console only writes that label and reads the records.
import { bilingual, type ZhEn } from "../i18n.js";
import { parseAnnotation } from "./annotation.js";
import { formatRelativeTime } from "./stationDisplay.js";

export const RESTART_REQUEST_LABEL = "rlark.io/restart-request";
export const RESTART_STATE_ANNOTATION = "rlark.io/restart-request-state";
export const MAINTENANCE_ANNOTATION = "rlark.io/maintenance";

// submitted: the label is written and the tuner has not picked it up; waiting: the tuner will do it but is held by
// one of its guards (why says which); acting: the robot is being lowered or rebooted; done/failed are terminal.
export type NodeRestartPhase =
  "submitted" | "waiting" | "acting" | "done" | "failed";
// The console's own request adds sending (the label is being written) and unconfirmed (the observation window closed
// without a terminal record, which does not mean the robot will not do it).
export type NodeRestartRequestPhase =
  NodeRestartPhase | "sending" | "unconfirmed";

export interface NodeRestartRecord {
  kind?: string;
  profile?: string;
  attempts?: number;
  was?: string;
  at?: number;
  said?: string;
  done?: string;
  // Why it was refused or given up; the tuner does not try it again.
  failed?: string;
}

export interface NodeRestartMaintenance {
  kind?: string;
  of?: string;
  state?: string;
  why?: string;
  since?: number;
}

export interface NodeRestartObservation {
  // The label's value: the request the Node asks for, whatever its id.
  request?: string;
  // rlark.io/restart-request-state, the last request record.
  record?: NodeRestartRecord;
  // rlark.io/maintenance, the maintenance the tuner is on now (of "request <id>" for a requested restart).
  maintenance?: NodeRestartMaintenance;
}

export interface NodeRestartOutstanding {
  request: string;
  phase: NodeRestartPhase;
  why: string;
}

export interface NodeRestartProgress {
  requestID: string;
  phase: NodeRestartRequestPhase;
  waiting?: string;
  error?: string;
  doneAt?: string;
}

// The whole-machine restart of a station as its card shows and starts it.
export interface StationRestart {
  available: boolean;
  pending: boolean;
  blocked?: string;
  request?: NodeRestartProgress;
  outstanding?: NodeRestartOutstanding;
  observation?: NodeRestartObservation;
  start: () => void;
}

// The request made from this page has not come to an end.
export const restartUnfinished = ({ request }: StationRestart) =>
  request !== undefined && request.phase !== "done" && request.phase !== "failed";

// Why another restart cannot be asked for now; "" when it can.
export function restartBlockedReason(restart: StationRestart, zh: boolean): string {
  if (restart.blocked) return restart.blocked;
  if (!restartUnfinished(restart)) return "";
  return bilingual(zh)(
    "这次重启还没有结束，等它结束或失败后再提交新的请求",
    "This restart has not finished; wait for it to end or fail before asking again",
  );
}

// The restart records of a Node as its GET returns them, from labels and annotations only.
export function readNodeRestart(
  labels?: Record<string, string>,
  annotations?: Record<string, string>,
): NodeRestartObservation {
  return {
    request: labels?.[RESTART_REQUEST_LABEL] || undefined,
    record: parseAnnotation<NodeRestartRecord | undefined>(annotations?.[RESTART_STATE_ANNOTATION], undefined),
    maintenance: parseAnnotation<NodeRestartMaintenance | undefined>(annotations?.[MAINTENANCE_ANNOTATION], undefined),
  };
}

// Where a request stands, from the Node's records; "" when the records say nothing of it (not picked up yet, or stale).
export function restartPhaseOf(
  observation: NodeRestartObservation,
  requestID: string | undefined,
): NodeRestartPhase | "" {
  if (!requestID) return "";
  const { record, maintenance } = observation;
  const recorded = record?.profile === requestID;
  const state = maintenance?.of === `request ${requestID}` ? maintenance.state : undefined;
  if (recorded && record.done) return "done";
  if (recorded && record.failed) return "failed";
  if (recorded || state === "lowering" || state === "acting") return "acting";
  if (state === "waiting" || state === "queued") return "waiting";
  return "";
}

// Why the tuner is holding or failed a request: its record's reason, its maintenance explanation, or the attempt's
// last words.
export function restartWhy(
  observation: NodeRestartObservation,
  requestID: string | undefined,
): string {
  if (!requestID) return "";
  const { record, maintenance } = observation;
  const recorded = record?.profile === requestID && !record.done;
  if (recorded && record.failed) return record.failed;
  if (maintenance?.of === `request ${requestID}`) return maintenance.why ?? "";
  return recorded ? (record.said ?? "") : "";
}

// The request still to be seen through on this Node, or none. A label whose request is recorded done or failed is
// history (the tuner never takes it up again), so another request may be made with a new id; a label the records do not explain
// is left alone rather than overwritten.
export function outstandingRestart(
  observation: NodeRestartObservation,
): NodeRestartOutstanding | undefined {
  const request = observation.request;
  if (!request) return undefined;
  const phase = restartPhaseOf(observation, request);
  if (phase === "done" || phase === "failed") return undefined;
  return {
    request,
    phase: phase || "submitted",
    why: restartWhy(observation, request),
  };
}

const restartPhases: Record<NodeRestartPhase, ZhEn> = {
  submitted: ["已提交", "Submitted"],
  waiting: ["等待中", "Waiting"],
  acting: ["重启中", "Restarting"],
  done: ["已重启", "Restarted"],
  failed: ["失败", "Failed"],
};

export function restartPhaseLabel(phase: NodeRestartPhase, zh: boolean): string {
  return restartPhases[phase][zh ? 0 : 1];
}

// A new request id every time: the tuner does a label value once, so a second click must not reuse the first one's
// completed value. It is a Kubernetes label value: lowercase alphanumerics and dashes, well under 63 characters.
export function newRestartRequestID(
  now = Date.now(),
  random = Math.random,
): string {
  const stamp = Math.floor(now / 1000).toString(36);
  const suffix = Math.floor(random() * 0x1000000)
    .toString(36)
    .padStart(4, "0")
    .slice(-4);
  return `ui-${stamp}-${suffix}`;
}

// The identity binding the request needs before it writes anything: the Node the name resolves to now must be the
// machine the station record is bound to (its UID reported by the agent), not a node of the same name that replaced it.
export function restartUIDMatches(
  recorded: string | undefined,
  observed: string | undefined,
): boolean {
  return Boolean(recorded) && recorded === observed;
}

// What the tile says of a request in each phase, and the explanation its tooltip carries. The done explanation ends
// with when it finished.
const requestPhases: Record<NodeRestartRequestPhase, { chip: ZhEn; explanation: ZhEn }> = {
  sending: {
    chip: ["请求中…", "sending…"],
    explanation: ["正在写入一次性重启请求标签", "Writing the one-shot restart request label"],
  },
  submitted: {
    chip: ["已提交", "submitted"],
    explanation: [
      "已写入节点标签 rlark.io/restart-request，等待 robot tuner 接手。节点配置不成立时它会拒绝，原因写在 rlark.io/restart-request-state。",
      "The Node label rlark.io/restart-request is written; the robot tuner has not picked it up yet. If the node profile does not hold it refuses, with the reason in rlark.io/restart-request-state.",
    ],
  },
  waiting: {
    chip: ["等待中", "waiting"],
    explanation: [
      "Tuner 已排上这次重启，但被轮次、急停、故障或人员值守的条件挡住",
      "The tuner has the restart scheduled but a guard (wave, emergency stop, fault, or attended power-off) holds it",
    ],
  },
  acting: {
    chip: ["正在重启", "restarting"],
    explanation: [
      "Tuner 正在执行：停驱动、降下、下电并重启整机（节点只差 kubelet 重启时只重启 kubelet，不下电）",
      "The tuner is doing it: stopping the driver, lowering the robot, powering off and rebooting (only kubelet, without powering off, when that is all the node profile needs)",
    ],
  },
  done: {
    chip: ["已重启", "restarted"],
    explanation: [
      "已重启（整机或只 kubelet，见 rlark.io/restart-request-state 的 kind），完成于",
      "Restarted (the machine, or only kubelet: see kind in rlark.io/restart-request-state)",
    ],
  },
  failed: {
    chip: ["失败", "failed"],
    explanation: ["这次重启失败，原因见节点记录", "The restart failed; see the Node's records"],
  },
  unconfirmed: {
    chip: ["未观测到结果", "not observed"],
    explanation: [
      "观测窗口内没有看到完成或失败；请求标签仍在节点上，Tuner 仍可能按它执行。刷新详情查看最新记录。",
      "No completion or failure was observed in the window; the request label is still on the Node and the tuner may still act on it. Refresh the details for the latest record.",
    ],
  },
};

// The long explanation of a request's state, for the tile's tooltip.
function restartTooltip(
  { phase, requestID, error, doneAt }: NodeRestartProgress,
  observation: NodeRestartObservation | undefined,
  now: number,
  zh: boolean,
): string {
  const t = bilingual(zh);
  const explanation = t(...requestPhases[phase].explanation);
  const why = observation && restartWhy(observation, requestID);
  const whyLine = why ? t(`Tuner：${why}`, `Tuner: ${why}`) : "";
  if (phase === "sending") return explanation;
  if (phase === "failed") return error || whyLine || explanation;
  const said = phase === "done" ? `${explanation} ${formatRelativeTime(doneAt, now, zh)}` : explanation;
  return [said, whyLine].filter(Boolean).join(" · ");
}

// The tile's one-line state: a short chip whose tooltip carries the explanation.
export function restartProgressText(
  progress: NodeRestartProgress,
  zh: boolean,
  observation?: NodeRestartObservation,
  now = Date.now(),
): { text: string; title: string } {
  const t = bilingual(zh);
  const { phase, requestID, waiting, doneAt } = progress;
  const chip = t(...requestPhases[phase].chip);
  const parts = [t("整机重启", "Restart"), phase === "submitted" ? `${requestID} ${chip}` : chip];
  if (phase === "waiting" && waiting) parts.push(waiting);
  if (phase === "done" && doneAt) parts.push(formatRelativeTime(doneAt, now, zh));
  return { text: parts.join(" · "), title: restartTooltip(progress, observation, now, zh) };
}

// The line for a request that predates this page view (another administrator's, or one left from earlier): shown on
// the tile so nobody submits a second request over an untracked one.
export function outstandingRestartText(
  state: NodeRestartOutstanding,
  zh: boolean,
): { text: string; title: string } {
  const t = bilingual(zh);
  return {
    text: `${t("整机重启", "Restart")} · ${state.request} ${restartPhaseLabel(state.phase, zh)}`,
    title:
      state.why ||
      t(
        "节点上已有这次重启请求；等它结束后再提交新的请求。",
        "The Node already carries this restart request; wait for it to finish before asking again.",
      ),
  };
}
