import { useEffect, useRef, useState } from "react";
import { stationsApi } from "../api";
import type { CRDNode } from "../../types";
import { confirmInPage } from "./ConfirmDialog";
import { robotReasonLabel } from "../lib/robotPose";
import {
  robotPowerNote,
  robotPowerState,
  type RobotPowerAction,
  type RobotPowerDesired,
} from "../lib/siteNodeDisplay";

// The desired power of robots' Nodes, which the Addon's power service converges on: one request for all, recorded by
// the Gateway with who made it. Of two requests for a robot the later one stands (the Gateway's "superseded"). onChanged
// reloads what the page shows once they are set. watch, when the page has one, is how the request is followed to the
// robot's own report: one bounded, slow series of reads, never a full page refresh.
export type RobotPowerRequestPhase =
  "sending" | "accepted" | "observed" | "unconfirmed" | "failed";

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
  observe: (targets: RobotPowerTarget[]) => Promise<RobotPowerNodes>;
}

// The power service acts on a request and publishes the robot's state the moment either changes, so a few robots are
// read by name at this pace; a larger batch reads the whole Node list, less often. A power-off also holds power-on back
// for about 10 s, which the shorter driver window does not have to cover.
const OBSERVE_INTERVAL_MS = 500;
const OBSERVE_LIST_INTERVAL_MS = 2000;
const OBSERVE_BY_NAME = 3;
const OBSERVED_LINGER_MS = 20000;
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
type RobotPowerOptions = {
  onCoalescedRefresh?: () => Promise<RobotPowerNodes>;
};

const batchState = (
  ask: RobotPowerAsk,
  items: RobotPowerBatchItem[],
): RobotPowerBatchState => {
  const count = (status: RobotPowerBatchItem["status"]) =>
    items.filter((item) => item.status === status).length;
  return {
    ...ask,
    total: items.length,
    succeeded: count("succeeded"),
    failed: count("failed"),
    running: count("running"),
    items,
  };
};

export function useRobotPower(
  zh: boolean,
  onChanged?: () => unknown,
  watch?: RobotPowerWatch,
  options: RobotPowerOptions = {},
) {
  const [pending, setPending] = useState(false);
  const [message, setMessage] = useState("");
  const [activeLabel, setActiveLabel] = useState("");
  const [failed, setFailed] = useState(false);
  const [requests, setRequests] = useState<Record<string, RobotPowerRequest>>(
    {},
  );
  const [batch, setBatch] = useState<RobotPowerBatchState | null>(null);
  const watchRef = useRef(watch);
  watchRef.current = watch;
  const timers = useRef<number[]>([]);
  // A request id per robot: a newer request makes an older observation stop touching that robot's state.
  const generations = useRef(new Map<string, number>());
  const sequence = useRef(0);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      timers.current.forEach((timer) => window.clearTimeout(timer));
      timers.current = [];
    };
  }, []);

  const updateRequest = (
    key: string,
    generation: number,
    patch: Partial<RobotPowerRequest>,
  ) => {
    if (!mounted.current || generations.current.get(key) !== generation) return;
    setRequests((current) =>
      current[key]
        ? { ...current, [key]: { ...current[key], ...patch } }
        : current,
    );
  };

  const schedule = (callback: () => void, delay: number) => {
    const timer = window.setTimeout(callback, delay);
    timers.current.push(timer);
    return timer;
  };

  const linger = (key: string, generation: number) => {
    schedule(() => {
      if (!mounted.current || generations.current.get(key) !== generation)
        return;
      setRequests((current) => {
        if (!current[key]) return current;
        const next = { ...current };
        delete next[key];
        return next;
      });
    }, OBSERVED_LINGER_MS);
  };

  // Reads the robot's own report on the page's existing Node source until it matches what was requested, the window
  // closes, or a newer request supersedes this one. The button is not kept disabled meanwhile: a newer request simply
  // replaces the desired state.
  const observe = (
    generation: number,
    ask: RobotPowerAsk,
    targets: RobotPowerTarget[],
  ) => {
    const observer = watchRef.current?.observe;
    if (!observer || !targets.length) return;
    const deadline = performance.now() + ACTION_WINDOW_MS[ask.action];
    const unresolved = new Set(targets.map((target) => target.key));
    const waiting = new Map<string, string>();
    const pace = (robots: number) =>
      robots > OBSERVE_BY_NAME && options.onCoalescedRefresh
        ? OBSERVE_LIST_INTERVAL_MS
        : OBSERVE_INTERVAL_MS;
    const step = async () => {
      if (!mounted.current) return;
      const live = targets.filter(
        (target) =>
          unresolved.has(target.key) &&
          generations.current.get(target.key) === generation,
      );
      if (!live.length) return;
      let nodes: RobotPowerNodes = {};
      try {
        nodes =
          live.length > OBSERVE_BY_NAME && options.onCoalescedRefresh
            ? await options.onCoalescedRefresh()
            : await observer(live);
      } catch {
        // An unreadable sample is not a failed device action; the bounded series tries again.
      }
      if (!mounted.current) return;
      for (const target of live) {
        if (generations.current.get(target.key) !== generation) {
          unresolved.delete(target.key);
          continue;
        }
        const node = nodes[target.key];
        if (!node) continue;
        const waitingReason = robotPowerNote(
          node.metadata.annotations?.["rlark.io/power"],
        ).waiting;
        if (waitingReason) waiting.set(target.key, waitingReason);
        if (robotPowerState(node.metadata.labels) === ask.desired) {
          unresolved.delete(target.key);
          updateRequest(target.key, generation, {
            phase: "observed",
            waiting: undefined,
            error: undefined,
          });
          linger(target.key, generation);
        } else {
          updateRequest(target.key, generation, {
            phase: "accepted",
            waiting: waitingReason || undefined,
          });
        }
      }
      if (!unresolved.size) return;
      if (performance.now() >= deadline) {
        for (const target of live) {
          if (
            unresolved.has(target.key) &&
            generations.current.get(target.key) === generation
          ) {
            updateRequest(target.key, generation, {
              phase: "unconfirmed",
              waiting: waiting.get(target.key) || undefined,
            });
          }
        }
        return;
      }
      schedule(step, pace(unresolved.size));
    };
    schedule(step, pace(targets.length));
  };

  const set = async (targets: RobotPowerTarget[], ask: RobotPowerAsk) => {
    if (!targets.length) return;
    const { desired, action, label } = ask;
    const names = targets.map((entry) => entry.node).join(zh ? "、" : ", ");
    if (
      !(await confirmInPage(
        zh
          ? `${label}：${names}\n\n请确认这些机器人周围安全、现场有人守着急停。`
          : `${label}: ${names}\n\nMake sure the robots' surroundings are safe and someone is at their emergency stops.`,
        label,
        zh,
      ))
    )
      return;
    const generation = ++sequence.current;
    setPending(true);
    setActiveLabel(label);
    setMessage("");
    setFailed(false);
    for (const target of targets)
      generations.current.set(target.key, generation);
    const startedAt = performance.now();
    setRequests((current) => ({
      ...current,
      ...Object.fromEntries(
        targets.map(({ key }): [string, RobotPowerRequest] => [
          key,
          { key, label, action, desired, phase: "sending", startedAt },
        ]),
      ),
    }));
    setBatch(
      batchState(
        ask,
        targets.map((target) => ({ ...target, status: "running" })),
      ),
    );
    const answers = await stationsApi
      .setRobotPower(
        targets.map((target) => ({
          namespace: target.namespace,
          name: target.node,
        })),
        desired,
      )
      .catch((error) =>
        targets.map(() => ({ status: 0, reason: (error as Error).message })),
      );
    const items = targets.map((target, index): RobotPowerBatchItem =>
      answers[index].status === 200
        ? { ...target, status: "succeeded" }
        : {
            ...target,
            status: "failed",
            error: robotReasonLabel(answers[index].reason, zh),
          },
    );
    for (const item of items)
      updateRequest(
        item.key,
        generation,
        item.status === "succeeded"
          ? { phase: "accepted" }
          : { phase: "failed", error: item.error },
      );
    if (!mounted.current) return;
    observe(
      generation,
      ask,
      items.filter((item) => item.status === "succeeded"),
    );
    // The page's own message and progress are the latest request's; each robot's is its card's.
    if (generation === sequence.current) {
      const failures = items
        .filter((item) => item.status === "failed")
        .map((item) => `${item.node}: ${item.error}`);
      setBatch(batchState(ask, items));
      setFailed(failures.length > 0);
      setMessage(
        failures.length
          ? failures.join("; ")
          : watchRef.current?.observe
            ? zh
              ? `已受理（${label}，${targets.length} 台）。卡片先显示「已受理」，观测到机器人真实状态后变为「已生效」；限时内没跟上的原因见节点注解 rlark.io/power 的 waiting。`
              : `Accepted (${label}, ${targets.length}). The cards show "Accepted" until the robots' own report confirms the state, then "Applied"; why one does not follow in time is in its Node's annotation rlark.io/power (waiting).`
            : zh
              ? `期望状态已改（${label}，${targets.length} 台），机器人马上跟上；没跟上的原因见节点注解 rlark.io/power 的 waiting。`
              : `Desired state set (${label}, ${targets.length}); the robots follow at once. Why one does not is in its Node's annotation rlark.io/power (waiting).`,
      );
      setPending(false);
    }
    await onChanged?.();
  };
  const retryFailed = async () => {
    if (batch)
      await set(
        batch.items
          .filter((item) => item.status === "failed")
          .map(({ key, node, namespace }) => ({ key, node, namespace })),
        batch,
      );
  };
  const dismissBatch = () => setBatch(null);
  const clear = () => {
    setMessage("");
    setFailed(false);
    setActiveLabel("");
  };
  return {
    pending,
    message,
    activeLabel,
    failed,
    requests,
    set,
    clear,
    batch,
    retryFailed,
    dismissBatch,
  };
}

export type RobotPower = ReturnType<typeof useRobotPower>;
