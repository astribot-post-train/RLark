// A whole-machine restart is asked for with the Node label rlark.io/restart-request, valued with the request's own id;
// the robot's node tuner runs each value once, under its own guards (node profile, a free robot, its wave). What became
// of it is the annotation rlark.io/restart-request-state. The console only writes that label and reads the records.
import { parseAnnotation } from "./annotation.js";
import { formatRelativeTime } from "./stationDisplay.js";

export const RESTART_REQUEST_LABEL = "rlark.io/restart-request";
export const RESTART_STATE_ANNOTATION = "rlark.io/restart-request-state";
export const MAINTENANCE_ANNOTATION = "rlark.io/maintenance";
export const PROFILE_STATE_LABEL = "rlark.io/node-profile-state";
export const PROFILE_REPORT_ANNOTATION = "rlark.io/node-profile-report";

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
  // rlark.io/node-profile-state: ok, or what a restart would be refused for.
  profileState?: string;
  // rlark.io/node-profile-report, which carries the refusal of a request as "restart request <id> refused, ...".
  report?: string;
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

// The restart records of a Node as its GET returns them, from labels and annotations only.
export function readNodeRestart(
  labels?: Record<string, string>,
  annotations?: Record<string, string>,
): NodeRestartObservation {
  return {
    request: labels?.[RESTART_REQUEST_LABEL] || undefined,
    record: parseAnnotation<NodeRestartRecord | undefined>(annotations?.[RESTART_STATE_ANNOTATION], undefined),
    maintenance: parseAnnotation<NodeRestartMaintenance | undefined>(annotations?.[MAINTENANCE_ANNOTATION], undefined),
    profileState: labels?.[PROFILE_STATE_LABEL] ?? "",
    report: annotations?.[PROFILE_REPORT_ANNOTATION] ?? "",
  };
}

const refused = (observation: NodeRestartObservation, requestID: string) =>
  (observation.report ?? "").includes(`restart request ${requestID} refused`);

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
  if (state === "failed") return "failed";
  if (recorded || state === "lowering" || state === "acting") return "acting";
  if (state === "waiting" || state === "queued") return "waiting";
  if (observation.request === requestID && refused(observation, requestID)) return "failed";
  return "";
}

// Why the tuner is holding or failed a request: its maintenance explanation, the attempt's last words, or the
// refusal it published against the node profile.
export function restartWhy(
  observation: NodeRestartObservation,
  requestID: string | undefined,
): string {
  if (!requestID) return "";
  const { record, maintenance } = observation;
  if (maintenance?.of === `request ${requestID}`) return maintenance.why ?? "";
  if (record?.profile === requestID && !record.done) return record.said ?? "";
  return refused(observation, requestID) ? observation.report?.trim() || "" : "";
}

// The request still to be seen through on this Node, or none. A label whose request is done or has failed is history
// (the tuner never repeats a value), so another request may be made with a new id; a label the records do not explain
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

type Said = [zh: string, en: string];

const restartPhases: Record<NodeRestartPhase, Said> = {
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

// The long explanation of a request's state, for the tile's tooltip.
export function restartTooltip(
  progress: NodeRestartProgress,
  observation: NodeRestartObservation | undefined,
  zh: boolean,
): string {
  const why = observation ? restartWhy(observation, progress.requestID) : "";
  const whyLine = why && `Tuner${zh ? "：" : ": "}${why}`;
  if (progress.phase === "sending")
    return zh ? "正在写入一次性重启请求标签" : "Writing the one-shot restart request label";
  if (progress.phase === "failed")
    return progress.error || whyLine || (zh ? "这次重启失败，原因见节点记录" : "The restart failed; see the Node's records");
  const doneAt = formatRelativeTime(progress.doneAt, Date.now(), zh);
  const explanations: Record<Exclude<NodeRestartRequestPhase, "sending" | "failed">, Said> = {
    submitted: [
      "已写入节点标签 rlark.io/restart-request，等待 robot tuner 接手。节点配置不成立时它会在 rlark.io/node-profile-report 里说明拒绝原因。",
      "The Node label rlark.io/restart-request is written; the robot tuner has not picked it up yet. If the node profile does not hold it publishes the refusal in rlark.io/node-profile-report.",
    ],
    waiting: [
      "Tuner 已排上这次重启，但被占用、轮次、急停或人员值守的条件挡住",
      "The tuner has the restart scheduled but a guard (occupancy, wave, emergency stop, or attended power-off) holds it",
    ],
    acting: [
      "Tuner 正在执行：停驱动、降下、下电并重启整机（节点只差 kubelet 重启时只重启 kubelet，不下电）",
      "The tuner is doing it: stopping the driver, lowering the robot, powering off and rebooting (only kubelet, without powering off, when that is all the node profile needs)",
    ],
    done: [
      `已重启（整机或只 kubelet，见 rlark.io/restart-request-state 的 kind），完成于 ${doneAt}`,
      `Restarted (the machine, or only kubelet: see kind in rlark.io/restart-request-state) ${doneAt}`,
    ],
    unconfirmed: [
      "观测窗口内没有看到完成或失败；请求标签仍在节点上，Tuner 仍可能按它执行。刷新详情查看最新记录。",
      "No completion or failure was observed in the window; the request label is still on the Node and the tuner may still act on it. Refresh the details for the latest record.",
    ],
  };
  return [explanations[progress.phase][zh ? 0 : 1], whyLine].filter(Boolean).join(" · ");
}

// The tile's one-line state: a short chip whose tooltip carries the explanation.
export function restartProgressText(
  progress: NodeRestartProgress,
  zh: boolean,
  observation?: NodeRestartObservation,
  now = Date.now(),
): { text: string; title: string } {
  const request = progress.requestID;
  const chips: Record<NodeRestartRequestPhase, Said> = {
    sending: ["整机重启 · 请求中…", "Restart · sending…"],
    submitted: [`整机重启 · ${request} 已提交`, `Restart · ${request} submitted`],
    waiting: ["整机重启 · 等待中", "Restart · waiting"],
    acting: ["整机重启 · 正在重启", "Restart · restarting"],
    done: ["整机重启 · 已重启", "Restart · restarted"],
    failed: ["整机重启 · 失败", "Restart · failed"],
    unconfirmed: ["整机重启 · 未观测到结果", "Restart · not observed"],
  };
  const detail =
    progress.phase === "waiting"
      ? progress.waiting
      : progress.phase === "done" && progress.doneAt
        ? formatRelativeTime(progress.doneAt, now, zh)
        : "";
  return {
    text: [chips[progress.phase][zh ? 0 : 1], detail].filter(Boolean).join(" · "),
    title: restartTooltip(progress, observation, zh),
  };
}

// The line for a request that predates this page view (another administrator's, or one left from earlier): shown on
// the tile so nobody submits a second request over an untracked one.
export function outstandingRestartText(
  state: NodeRestartOutstanding,
  zh: boolean,
): { text: string; title: string } {
  const label = restartPhaseLabel(state.phase, zh);
  return {
    text: zh ? `整机重启 · ${state.request} ${label}` : `Restart · ${state.request} ${label}`,
    title:
      state.why ||
      (zh
        ? "节点上已有这次重启请求；等它结束后再提交新的请求。"
        : "The Node already carries this restart request; wait for it to finish before asking again."),
  };
}
