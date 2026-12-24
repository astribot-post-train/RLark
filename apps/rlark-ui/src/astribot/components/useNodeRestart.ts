import { useRef } from "react";
import { ApiError } from "../../api";
import { nodesApi } from "../../backend";
import type { CRDNode } from "../../types";
import { stationsApi } from "../api";
import { bilingual } from "../i18n";
import { useTrackedRequests } from "./useTrackedRequests";
import {
  outstandingRestart,
  readNodeRestart,
  restartPhaseOf,
  restartUIDMatches,
  restartWhy,
  type NodeRestartObservation,
  type NodeRestartProgress,
} from "../lib/nodeRestart";
import { newRequestID } from "../lib/requestID";

// The request is a one-shot Node label, not a command: the Gateway writes it, the robot's agent syncs it down and the
// tuner acts on it once under its own guards. The console follows the Node's own records (rlark.io/restart-request-state
// and rlark.io/maintenance) with a bounded series of by-name reads, never a page refresh loop; when the outcome is
// terminal it asks the page to reload once.
const RESTART_OBSERVE_INTERVAL_MS = 1000;
// A restart lowers the robot, waits about ten seconds, boots the host, and only then can the tuner record "done".
const RESTART_WINDOW_MS = 8 * 60 * 1000;
const LINGER_MS = 60_000;

export interface NodeRestartRequest extends NodeRestartProgress {
  key: string;
  node: string;
  namespace: string;
  startedAt: number;
  // The Node's records as the last by-name read showed them.
  observation?: NodeRestartObservation;
}

export interface NodeRestartTarget {
  key: string;
  node: string;
  namespace: string;
  // The UID the station record is bound to: the restart is not written to a same-named replacement machine.
  nodeUID: string;
}

type Tracked = ReturnType<typeof useTrackedRequests<NodeRestartRequest, string>>;

type Text = ReturnType<typeof bilingual>;

// Why no restart may be written to this Node; undefined when one may.
function restartRefusal(node: CRDNode, target: NodeRestartTarget, t: Text): string | undefined {
  if (!restartUIDMatches(target.nodeUID, node.status?.kubernetesNodeUID))
    return t(
      `管理 Node 的 UID（${node.status?.kubernetesNodeUID || "未上报"}）与场站记录的 ${target.nodeUID || "（空）"} 不一致；这台机器可能已经更换，请到现场核对并重新入网，不能按旧身份重启。`,
      `The management Node's UID (${node.status?.kubernetesNodeUID || "not reported"}) does not match the station record's ${target.nodeUID || "(empty)"}; the machine may have been replaced. Check it on site and enroll it again instead of restarting under the old identity.`,
    );
  const outstanding = outstandingRestart(readNodeRestart(node.metadata.labels, node.metadata.annotations));
  if (!outstanding) return undefined;
  const { request, phase, why } = outstanding;
  return t(
    `节点上已有未完成的重启请求 ${request}（${phase}）${why ? `：${why}` : ""}。等它结束后再提交新的请求，避免无人跟踪的排队重启。`,
    `The Node already carries an unfinished restart request ${request} (${phase})${why ? `: ${why}` : ""}. Wait for it to finish before asking again, so no untracked restart is queued.`,
  );
}

function unreadableText(node: string, reason: unknown, t: Text): string {
  const why = (reason as Error).message;
  return t(
    `读不到管理 Node ${node}，无法确认这台机器：${why}`,
    `The management Node ${node} cannot be read, so this machine cannot be confirmed: ${why}`,
  );
}

function submitFailure(reason: unknown, t: Text): string {
  return reason instanceof ApiError && reason.status === 409
    ? t(
        "节点在这次提交前已被其他请求修改（409）。请重新检测，确认没有别人正在重启这台机器后再提交；本次不会自动重试写入。",
        "The Node changed before this submission (409). Re-check, confirm nobody else is restarting this machine, then submit again; the write is not retried automatically.",
      )
    : (reason as Error).message;
}

function submittedText(node: string, requestID: string, t: Text): string {
  return t(
    `已写入整机重启请求 ${requestID}（${node}）。急停、故障或其他维护会让它排队，节点配置不成立时会被拒绝；卡片会显示等待、重启中或已重启。`,
    `The restart request ${requestID} is written for ${node}. An emergency stop, a fault or another maintenance holds it back, and a node profile that does not hold refuses it; the card shows waiting, restarting, or restarted.`,
  );
}

const sendingRequest = (
  { key, node: name, namespace }: NodeRestartTarget,
  { metadata }: CRDNode,
  requestID: string,
): NodeRestartRequest => ({
  key,
  node: name,
  namespace,
  requestID,
  phase: "sending",
  startedAt: performance.now(),
  observation: readNodeRestart(metadata.labels, metadata.annotations),
});

// Where the request stands by the Node's own records, which only speak for the machine the station record is bound to.
function readProgress(
  node: CRDNode,
  target: NodeRestartTarget,
  requestID: string,
  t: Text,
): Partial<NodeRestartRequest> {
  const observedUID = node.status?.kubernetesNodeUID;
  if (!restartUIDMatches(target.nodeUID, observedUID))
    return {
      phase: "failed",
      error: t(
        `观察期间管理 Node 的 UID（${observedUID || "未上报"}）与记录绑定的 ${target.nodeUID} 不一致，这台机器可能已被替换；不再把它的记录当作原机器人。`,
        `The management Node's UID (${observedUID || "not reported"}) no longer matches the record's ${target.nodeUID}; the machine may have been replaced, so its records are no longer attributed to the original robot.`,
      ),
    };
  const observation = readNodeRestart(node.metadata.labels, node.metadata.annotations);
  const phase = restartPhaseOf(observation, requestID);
  const why = restartWhy(observation, requestID);
  if (phase === "done")
    return { observation, phase, doneAt: observation.record?.done, waiting: undefined, error: undefined };
  if (phase === "failed") return { observation, phase, error: why || t("这次重启失败", "The restart failed") };
  if (observation.request && observation.request !== requestID)
    return {
      observation,
      phase: "failed",
      error: t(
        `节点上的重启请求已变为 ${observation.request}，这次请求不再有结果`,
        `The Node's restart request changed to ${observation.request}; this request will not be carried out`,
      ),
    };
  return { observation, phase: phase || "submitted", waiting: why || undefined };
}

function observeRestart(
  tracked: Tracked,
  target: NodeRestartTarget,
  requestID: string,
  zh: boolean,
  onChanged?: () => unknown,
) {
  const { current, schedule, update, linger } = tracked;
  const deadline = performance.now() + RESTART_WINDOW_MS;
  const step = async () => {
    if (!current(target.key, requestID)) return;
    // An unreadable Node is not a failed restart; the bounded series tries again.
    const node = await nodesApi.get(target.node, { namespace: target.namespace }).catch(() => undefined);
    if (!current(target.key, requestID)) return;
    const progress = node && readProgress(node, target, requestID, bilingual(zh));
    if (progress) update(target.key, requestID, progress);
    if (progress?.phase === "done" || progress?.phase === "failed") {
      linger(target.key, requestID);
      if (progress.phase === "done") void onChanged?.();
      return;
    }
    if (performance.now() >= deadline) {
      update(target.key, requestID, { phase: "unconfirmed" });
      linger(target.key, requestID);
      return;
    }
    schedule(() => void step(), RESTART_OBSERVE_INTERVAL_MS);
  };
  schedule(() => void step(), RESTART_OBSERVE_INTERVAL_MS);
}

export function useNodeRestart(zh: boolean, onChanged?: () => unknown) {
  const t = bilingual(zh);
  const tracked = useTrackedRequests<NodeRestartRequest, string>(LINGER_MS);
  const { generations, mounted, update, report } = tracked;
  const busy = useRef(false);
  const fail = (text: string) => report(text, true);

  const submit = async (target: NodeRestartTarget) => {
    let node: CRDNode;
    try {
      node = await nodesApi.get(target.node, { namespace: target.namespace });
    } catch (reason) {
      fail(unreadableText(target.node, reason, t));
      return;
    }
    const refusal = restartRefusal(node, target, t);
    if (refusal) {
      fail(refusal);
      return;
    }
    const requestID = newRequestID("ui");
    // The read that passed the outstanding-request check pins the object: a 409 is reported, not retried.
    const resourceVersion = node.metadata.resourceVersion!;
    generations.current.set(target.key, requestID);
    const sending = sendingRequest(target, node, requestID);
    tracked.setRequests((all) => ({ ...all, [target.key]: sending }));
    try {
      await stationsApi.requestRestart(target.node, target.namespace, requestID, resourceVersion, target.nodeUID);
    } catch (reason) {
      const error = submitFailure(reason, t);
      update(target.key, requestID, { phase: "failed", error });
      tracked.linger(target.key, requestID);
      fail(`${target.node}: ${error}`);
      return;
    }
    if (!mounted.current) return;
    update(target.key, requestID, { phase: "submitted" });
    report(submittedText(target.node, requestID, t), false);
    await onChanged?.();
    observeRestart(tracked, target, requestID, zh, onChanged);
  };

  const start = async (target: NodeRestartTarget) => {
    if (busy.current) return;
    busy.current = true;
    tracked.begin(target.node);
    try {
      await submit(target);
    } finally {
      busy.current = false;
      if (mounted.current) tracked.setPending(false);
    }
  };

  return { ...tracked.view, start };
}
