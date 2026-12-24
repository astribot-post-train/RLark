import { useRef, useState } from "react";
import { stationsApi } from "../api";
import { bilingual } from "../i18n";
import type { CRDNode } from "../../types";
import { confirmInPage } from "./ConfirmDialog";
import { useTrackedRequests } from "./useTrackedRequests";
import { robotPowerState, robotSafetyCheck, type RobotPowerAction, type RobotPowerDesired } from "../lib/robotPower";
import { robotPowerNote } from "../lib/robotPowerNote";
import { robotReasonLabel } from "../lib/robotReasons";

// The desired power of robots' Nodes, which the Addon's power service converges on: one request for all, recorded by
// the Gateway with who made it. Of two requests for a robot the later one stands (the Gateway's "superseded"). onChanged
// reloads what the page shows once they are set. watch, when the page has one, is how the request is followed to the
// robot's own report: one bounded, slow series of reads, never a full page refresh.
export type RobotPowerRequestPhase = "sending" | "accepted" | "observed" | "unconfirmed" | "failed";

export interface RobotPowerRequest {
  key: string;
  label: string;
  action: RobotPowerAction;
  desired: RobotPowerDesired;
  phase: RobotPowerRequestPhase;
  startedAt: number;
  // The power service's rlark.io/power waiting text, when it reports one.
  waiting?: string;
  error?: string;
}

export interface RobotPowerTarget {
  key: string;
  node: string;
  namespace: string;
}

export interface RobotPowerAsk {
  desired: RobotPowerDesired;
  action: RobotPowerAction;
  label: string;
}

export type RobotPowerNodes = Partial<Record<string, CRDNode>>;

export interface RobotPowerWatch {
  // Reads these robots' Nodes by name.
  observe: (targets: RobotPowerTarget[]) => Promise<RobotPowerNodes>;
  // Reads the whole Node list.
  refreshAll: () => Promise<RobotPowerNodes>;
}

// The power service acts on a request and publishes the robot's state the moment either changes, so a few robots are
// read by name at this pace; a larger batch reads the whole Node list, less often. A power-off also holds power-on back
// for about 10 s, which the shorter driver window does not have to cover.
const OBSERVE_INTERVAL_MS = 500;
const OBSERVE_LIST_INTERVAL_MS = 2000;
const OBSERVE_BY_NAME = 3;
const LINGER_MS = 20000;
const ACTION_WINDOW_MS: Record<RobotPowerAction, number> = {
  driver_on: 30000,
  driver_off: 30000,
  power_on: 60000,
  power_off: 75000,
};

export type RobotPowerBatchItem = RobotPowerTarget & {
  status: "running" | "succeeded" | "failed";
  error?: string;
};
export type RobotPowerBatchState = RobotPowerAsk & {
  total: number;
  succeeded: number;
  failed: number;
  running: number;
  items: RobotPowerBatchItem[];
};

const batchState = (ask: RobotPowerAsk, items: RobotPowerBatchItem[]): RobotPowerBatchState => {
  const count = (status: RobotPowerBatchItem["status"]) => items.filter((item) => item.status === status).length;
  return {
    ...ask,
    total: items.length,
    succeeded: count("succeeded"),
    failed: count("failed"),
    running: count("running"),
    items,
  };
};

type Tracked = ReturnType<typeof useTrackedRequests<RobotPowerRequest, number>>;

// Reads the robot's own report on the page's existing Node source until it matches what was requested, the window
// closes, or a newer request supersedes this one.
function observePower({
  tracked,
  watch,
  generation,
  ask,
  targets,
}: {
  tracked: Tracked;
  watch: RobotPowerWatch;
  generation: number;
  ask: RobotPowerAsk;
  targets: RobotPowerTarget[];
}) {
  const { current, mounted, schedule, linger, update } = tracked;
  const deadline = performance.now() + ACTION_WINDOW_MS[ask.action];
  const waiting = new Map<string, string>();
  const pace = (robots: number) => (robots > OBSERVE_BY_NAME ? OBSERVE_LIST_INTERVAL_MS : OBSERVE_INTERVAL_MS);

  // Whether the robot's Node shows what was asked; its card says so, or what the robot waits for.
  const observe = ({ key }: RobotPowerTarget, node: CRDNode | undefined) => {
    if (!node) return false;
    const reason = robotPowerNote(node.metadata.annotations?.["rlark.io/power"]).waiting;
    if (reason) waiting.set(key, reason);
    if (robotPowerState(node.metadata.labels) !== ask.desired) {
      update(key, generation, { phase: "accepted", waiting: reason || undefined });
      return false;
    }
    update(key, generation, { phase: "observed", waiting: undefined, error: undefined });
    linger(key, generation);
    return true;
  };

  let unresolved = targets;
  const step = async () => {
    unresolved = unresolved.filter(({ key }) => current(key, generation));
    if (!unresolved.length) return;
    let nodes: RobotPowerNodes = {};
    try {
      nodes = unresolved.length > OBSERVE_BY_NAME ? await watch.refreshAll() : await watch.observe(unresolved);
    } catch {
      // An unreadable sample is not a failed device action; the bounded series tries again.
    }
    if (!mounted.current) return;
    unresolved = unresolved.filter((target) => !observe(target, nodes[target.key]));
    if (!unresolved.length) return;
    if (performance.now() < deadline) {
      schedule(step, pace(unresolved.length));
      return;
    }
    for (const { key } of unresolved) update(key, generation, { phase: "unconfirmed", waiting: waiting.get(key) });
  };
  schedule(step, pace(targets.length));
}

// Sends the request for all targets at once and says what became of each.
async function sendPower(
  targets: RobotPowerTarget[],
  desired: RobotPowerDesired,
  zh: boolean,
): Promise<RobotPowerBatchItem[]> {
  const answers = await stationsApi
    .setRobotPower(
      targets.map((target) => ({ namespace: target.namespace, name: target.node })),
      desired,
    )
    .catch((error) => targets.map(() => ({ status: 0, reason: (error as Error).message })));
  return targets.map((target, index) =>
    answers[index].status === 200
      ? { ...target, status: "succeeded" }
      : { ...target, status: "failed", error: robotReasonLabel(answers[index].reason, zh) },
  );
}

function powerQuestion(targets: RobotPowerTarget[], { label }: RobotPowerAsk, zh: boolean): string {
  const t = bilingual(zh);
  const names = targets.map((target) => target.node).join(t("、", ", "));
  return `${label}${t("：", ": ")}${names}\n\n${t(...robotSafetyCheck)}`;
}

function acceptedText({ label }: RobotPowerAsk, count: number, watched: boolean, zh: boolean): string {
  const t = bilingual(zh);
  return watched
    ? t(
        `已受理（${label}，${count} 台）。卡片先显示「已受理」，观测到机器人真实状态后变为「已生效」；限时内没跟上的原因见节点注解 rlark.io/power 的 waiting。`,
        `Accepted (${label}, ${count}). The cards show "Accepted" until the robots' own report confirms the state, then "Applied"; why one does not follow in time is in its Node's annotation rlark.io/power (waiting).`,
      )
    : t(
        `期望状态已改（${label}，${count} 台），机器人马上跟上；没跟上的原因见节点注解 rlark.io/power 的 waiting。`,
        `Desired state set (${label}, ${count}); the robots follow at once. Why one does not is in its Node's annotation rlark.io/power (waiting).`,
      );
}

const sendingRequests = (targets: RobotPowerTarget[], ask: RobotPowerAsk): Record<string, RobotPowerRequest> => {
  const startedAt = performance.now();
  const { label, action, desired } = ask;
  return Object.fromEntries(
    targets.map(({ key }) => [key, { key, label, action, desired, phase: "sending", startedAt }]),
  );
};

export function useRobotPower(zh: boolean, onChanged?: () => unknown, watch?: RobotPowerWatch) {
  const tracked = useTrackedRequests<RobotPowerRequest, number>(LINGER_MS);
  const { generations, mounted, report, update } = tracked;
  const [batch, setBatch] = useState<RobotPowerBatchState | null>(null);
  const watchRef = useRef(watch);
  watchRef.current = watch;
  const sequence = useRef(0);

  // Shows the request on the robots' cards as being sent; from now on it is the one that owns them.
  const showSending = (targets: RobotPowerTarget[], ask: RobotPowerAsk) => {
    const generation = ++sequence.current;
    tracked.begin(ask.label);
    for (const target of targets) generations.current.set(target.key, generation);
    const sending = sendingRequests(targets, ask);
    tracked.setRequests((current) => ({ ...current, ...sending }));
    const running = targets.map((target): RobotPowerBatchItem => ({ ...target, status: "running" }));
    setBatch(batchState(ask, running));
    return generation;
  };

  // Shows on the robots' cards what became of the request, and follows it on those that took it.
  const settleCards = (items: RobotPowerBatchItem[], ask: RobotPowerAsk, generation: number) => {
    const succeeded = items.filter((item) => item.status === "succeeded");
    for (const { key } of succeeded) update(key, generation, { phase: "accepted" });
    for (const { key, status, error } of items) {
      if (status !== "failed") continue;
      update(key, generation, { phase: "failed", error });
      tracked.linger(key, generation);
    }
    if (!mounted.current) return;
    if (watchRef.current && succeeded.length) {
      observePower({ tracked, watch: watchRef.current, generation, ask, targets: succeeded });
    }
  };

  const set = async (targets: RobotPowerTarget[], ask: RobotPowerAsk) => {
    if (!targets.length) return;
    if (!(await confirmInPage(powerQuestion(targets, ask, zh), ask.label, zh))) return;
    const generation = showSending(targets, ask);
    const items = await sendPower(targets, ask.desired, zh);
    settleCards(items, ask, generation);
    if (!mounted.current) return;
    // The page's own message and progress are the latest request's; each robot's is its card's.
    if (generation === sequence.current) {
      const failures = items.flatMap(({ node, status, error }) => (status === "failed" ? [`${node}: ${error}`] : []));
      setBatch(batchState(ask, items));
      report(failures.join("; ") || acceptedText(ask, targets.length, Boolean(watchRef.current), zh), failures.length > 0);
      tracked.setPending(false);
    }
    await onChanged?.();
  };

  const retryFailed = async () => {
    if (!batch) return;
    const failed = batch.items.filter((item) => item.status === "failed");
    await set(
      failed.map(({ key, node, namespace }) => ({ key, node, namespace })),
      batch,
    );
  };
  return { ...tracked.view, set, batch, retryFailed, dismissBatch: () => setBatch(null) };
}

export type RobotPower = ReturnType<typeof useRobotPower>;
