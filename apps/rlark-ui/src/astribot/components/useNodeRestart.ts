import { useRef } from "react";
import { ApiError } from "../../api";
import { nodesApi } from "../../backend";
import type { CRDNode } from "../../types";
import { stationsApi } from "../api";
import { bilingual, type ZhEn } from "../i18n";
import { useTrackedRequests } from "./useTrackedRequests";
import {
  outstandingRestart, readNodeRestart, restartPhaseOf, restartUIDMatches, restartWhy,
  type NodeRestartObservation, type NodeRestartProgress,
} from "../lib/nodeRestart";
import {
  changedSinceRead, identityMismatch, nodeUnreadable, overtakenBy, replacedMeanwhile, restartOutstanding, restartSubmitted,
} from "../lib/nodeRestartText";
import { newRequestID } from "../lib/randomUUID";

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

// Why no restart may be written to this Node; undefined when one may.
function restartRefusal(node: CRDNode, target: NodeRestartTarget): ZhEn | undefined {
  if (!restartUIDMatches(target.nodeUID, node.status?.kubernetesNodeUID))
    return identityMismatch(target.nodeUID, node.status?.kubernetesNodeUID);
  const outstanding = outstandingRestart(readNodeRestart(node.metadata.labels, node.metadata.annotations));
  return outstanding && restartOutstanding(outstanding);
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
  t: ReturnType<typeof bilingual>,
): Partial<NodeRestartRequest> {
  const observedUID = node.status?.kubernetesNodeUID;
  if (!restartUIDMatches(target.nodeUID, observedUID))
    return { phase: "failed", error: t(...replacedMeanwhile(target.nodeUID, observedUID)) };
  const observation = readNodeRestart(node.metadata.labels, node.metadata.annotations);
  const phase = restartPhaseOf(observation, requestID);
  const why = restartWhy(observation, requestID);
  if (phase === "done")
    return { observation, phase, doneAt: observation.record?.done, waiting: undefined, error: undefined };
  if (phase === "failed") return { observation, phase, error: why || t("这次重启失败", "The restart failed") };
  if (observation.request && observation.request !== requestID)
    return { observation, phase: "failed", error: t(...overtakenBy(observation.request)) };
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
      fail(t(...nodeUnreadable(target.node, reason as Error)));
      return;
    }
    const refusal = restartRefusal(node, target);
    if (refusal) {
      fail(t(...refusal));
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
      const changed = reason instanceof ApiError && reason.status === 409;
      const error = changed ? t(...changedSinceRead) : (reason as Error).message;
      update(target.key, requestID, { phase: "failed", error });
      tracked.linger(target.key, requestID);
      fail(`${target.node}: ${error}`);
      return;
    }
    if (!mounted.current) return;
    update(target.key, requestID, { phase: "submitted" });
    report(t(...restartSubmitted(target.node, requestID)), false);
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
