import { useEffect, useRef, useState } from "react";
import { ApiError } from "../../api";
import type { ClusterSummary } from "../../types";
import { stationsApi, type StationItem } from "../api";
import { bilingual } from "../i18n";
import type { NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import { clusterForStation, stationPhase, stationRecoveryHint } from "../lib/stationDisplay";
import { keyOf } from "../lib/stationKeys";
import { assessRobotRejoin } from "../lib/robotRejoin";
import { findRejoins, submitRejoin } from "../lib/robotRejoinRequest";
import {
  rejoinBusy,
  rejoinCoarseKey,
  rejoinObservation,
  type RejoinRobot,
  type RobotRejoinCardState,
  type RobotRejoinTrack,
} from "../lib/robotRejoinTask";
import { readRejoinTracks, removeRejoinTrack, writeRejoinTrack } from "../lib/robotRejoinTracks";
import { clearRejoinObservations, publishRejoinObservation } from "../lib/rejoinObservations";

// How often a non-terminal rejoin is read, and how many misses mean the NodeOperation never appeared.
const REJOIN_POLL_MS = 2000;
const REJOIN_MISS_LIMIT = 10;

type SiteDataState = "loading" | "ready" | "unavailable";
type RejoinTasks = ReturnType<typeof useRejoinTasks>;

// The cards' tasks by station key. A stage change goes only to the card that shows it, through the published
// observations: the page is drawn again for a change of the coarse key alone.
function useRejoinTasks(zh: boolean) {
  const [tasks, setTasks] = useState<Record<string, RobotRejoinCardState>>({});
  const latest = useRef(tasks);
  latest.current = tasks;
  const zhRef = useRef(zh);
  zhRef.current = zh;
  const page = useRef<AbortController | null>(null);

  // Requests answered after a language switch speak the new language.
  const say = (zhText: string, enText: string) => bilingual(zhRef.current)(zhText, enText);
  const commit = (key: string, task: RobotRejoinCardState | undefined) => {
    if (page.current?.signal.aborted) return;
    publishRejoinObservation(key, task && rejoinObservation(task, zhRef.current));
    if (task && rejoinCoarseKey(latest.current[key]) === rejoinCoarseKey(task)) return;
    const next = { ...latest.current };
    if (task) next[key] = task;
    else delete next[key];
    latest.current = next;
    setTasks(next);
  };

  useEffect(() => {
    const controller = new AbortController();
    page.current = controller;
    return () => {
      controller.abort();
      clearRejoinObservations();
    };
  }, []);

  useEffect(() => {
    for (const [key, task] of Object.entries(latest.current)) {
      publishRejoinObservation(key, rejoinObservation(task, zh));
    }
  }, [zh]);

  return { tasks, latest, page, say, commit };
}

// Reads every rejoin under way until it ends. One that was accepted and never appears is given up.
function useRejoinPolling({ tasks, latest, say, commit }: RejoinTasks) {
  const misses = useRef<Record<string, number>>({});

  const missed = (key: string, { operationName }: RobotRejoinTrack) => {
    misses.current[key] = (misses.current[key] ?? 0) + 1;
    if (misses.current[key] !== REJOIN_MISS_LIMIT) return;
    const task = latest.current[key];
    if (task?.track?.operationName !== operationName || task.operation) return;
    const seconds = (REJOIN_MISS_LIMIT * REJOIN_POLL_MS) / 1000;
    const error = say(
      `重接已提交，但 ${seconds} 秒内没有读到 NodeOperation ${operationName}。没有把它显示成进行中的阶段。可再试一次，或使用手动重新接入。`,
      `Rejoin was submitted, but NodeOperation ${operationName} was not readable within ${seconds}s. It is not shown as in progress. Try again, or use manual rejoin.`,
    );
    commit(key, { ...task, submitting: false, error });
  };
  const read = async (key: string, track: RobotRejoinTrack, signal: AbortSignal) => {
    try {
      const operation = await stationsApi.getNodeOperation(track.operationName, track.clusterID, signal);
      if (signal.aborted) return;
      misses.current[key] = 0;
      commit(key, { track, operation });
    } catch (reason) {
      if (!signal.aborted && reason instanceof ApiError && reason.status === 404) missed(key, track);
    }
  };

  const underWay = Object.entries(tasks)
    .filter(([, task]) => task.track && rejoinBusy(task))
    .map(([key, task]) => `${key}:${task.track?.operationName}`)
    .sort()
    .join("|");
  useEffect(() => {
    if (!underWay) return;
    const controller = new AbortController();
    let running = false;
    const tick = async () => {
      if (running) return;
      running = true;
      await Promise.all(
        Object.entries(latest.current).map(
          ([key, task]) => task.track && rejoinBusy(task) && read(key, task.track, controller.signal),
        ),
      );
      running = false;
    };
    const timer = window.setInterval(() => void tick(), REJOIN_POLL_MS);
    void tick();
    return () => {
      controller.abort();
      window.clearInterval(timer);
    };
    // Only a change of the tasks under way starts the polling anew.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [underWay]);

  return (key: string) => {
    misses.current[key] = 0;
  };
}

// Takes up the robots' rejoins each time the station snapshot settles.
function useRejoinDiscovery(
  { latest, commit }: RejoinTasks,
  {
    items,
    clusters,
    siteDataState,
    isRobotItem,
  }: {
    items: StationItem[];
    clusters: ClusterSummary[];
    siteDataState: SiteDataState;
    isRobotItem: (item: StationItem) => boolean;
  },
) {
  const adopt = async (robots: Map<string, RejoinRobot>, signal: AbortSignal) => {
    const found = await findRejoins(robots, readRejoinTracks(window.sessionStorage), signal);
    if (signal.aborted) return;
    for (const [key, task] of found) {
      const shown = latest.current[key];
      if (shown?.error || rejoinBusy(shown)) continue;
      writeRejoinTrack(window.sessionStorage, task.track!);
      commit(key, task);
    }
  };

  useEffect(() => {
    if (siteDataState === "loading" || items.length === 0 || clusters.length === 0) return;
    const robots = new Map<string, RejoinRobot>();
    for (const item of items) {
      if (!isRobotItem(item) || stationPhase(item) === "Retired") continue;
      const cluster = clusterForStation(clusters, item.metadata.namespace);
      if (!cluster) continue;
      const key = keyOf(item);
      if (stationPhase(item) !== "Bound") {
        robots.set(key, { clusterID: cluster.id, nodeName: item.metadata.name });
      } else if (!rejoinBusy(latest.current[key])) {
        // The robot is back: its ended rejoin is not what a later time offline is about.
        removeRejoinTrack(window.sessionStorage, cluster.id, item.metadata.name);
        if (latest.current[key]) commit(key, undefined);
      }
    }
    const controller = new AbortController();
    void adopt(robots, controller.signal);
    return () => controller.abort();
    // The rest is made anew with each drawing of the page and does not change what is found.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [siteDataState, items, clusters]);
}

interface RobotRejoinInputs {
  items: StationItem[];
  clusters: ClusterSummary[];
  siteDataState: SiteDataState;
  siteDataStateOf: (item: StationItem) => SiteDataState;
  now: number;
  zh: boolean;
  isRobotItem: (item: StationItem) => boolean;
  siteNodeOf: (item: StationItem) => SiteNode | undefined;
  admissionOf: (item: StationItem) => NodeAdmission | undefined;
  labelsOf: (item: StationItem) => Record<string, string> | undefined;
}

export function useRobotRejoin({
  items, clusters, siteDataState, siteDataStateOf, now, zh, isRobotItem, siteNodeOf, admissionOf, labelsOf,
}: RobotRejoinInputs) {
  const [rejoinNotice, setRejoinNotice] = useState<Record<string, string>>({});
  const store = useRejoinTasks(zh);
  const resetMisses = useRejoinPolling(store);
  useRejoinDiscovery(store, { items, clusters, siteDataState, isRobotItem });

  // A joined robot submits one rejoin for its Machine. No confirmation and no SSH password.
  const submitRobotRejoin = async (item: StationItem, key: string) => {
    if (rejoinBusy(store.latest.current[key])) return;
    const assessment = assessRobotRejoin({
      zh,
      stationPhase: stationPhase(item),
      identityVerified: siteNodeOf(item)?.identity_verified,
      siteDataState: siteDataStateOf(item),
      admission: admissionOf(item),
    });
    const explain = (message: string) =>
      setRejoinNotice((current) => ({ ...current, [key]: `${stationRecoveryHint(item, now, zh)} ${message}` }));
    if (assessment.kind !== "joined-offline") {
      explain(assessment.message);
      return;
    }
    const cluster = clusterForStation(clusters, item.metadata.namespace);
    if (!cluster) {
      explain(
        store.say(
          "没有唯一的集群记录，没有提交重接。",
          "There is no single cluster record, so no rejoin was submitted.",
        ),
      );
      return;
    }
    const signal = store.page.current!.signal;
    setRejoinNotice((current) => Object.fromEntries(Object.entries(current).filter(([other]) => other !== key)));
    resetMisses(key);
    store.commit(key, { submitting: true });
    const robot = { clusterID: cluster.id, nodeName: item.metadata.name };
    const task = await submitRejoin(robot, labelsOf(item)?.["rlark.io/robot-model"], store.say, signal);
    if (signal.aborted) return;
    if (task.track) writeRejoinTrack(window.sessionStorage, task.track);
    store.commit(key, task);
  };

  return { rejoinNotice, rejoinTasks: store.tasks, submitRobotRejoin };
}
