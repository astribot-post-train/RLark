import { useEffect, useRef, useState } from "react";
import { ApiError } from "../../api";
import type { ClusterSummary } from "../../types";
import { machinesApi, stationsApi, type NodeOperation, type StationItem } from "../api";
import type { NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import { clusterForStation, stationPhase, stationRecoveryHint } from "../lib/stationDisplay";
import { assessRobotRejoin } from "../lib/robotRejoin";
import {
  isRejoinTerminal,
  isRobotRejoinOperation,
  machinesForRejoin,
  newRejoinRequestID,
  pickRejoinOperation,
  readOperationPages,
  readRejoinTracks,
  rejoinBusy,
  rejoinCoarseKey,
  rejoinObservation,
  removeRejoinTrack,
  robotModelForRejoin,
  writeRejoinTrack,
  type RobotRejoinCardState,
  type RobotRejoinTrack,
} from "../lib/robotRejoinTask";
import { clearRejoinObservations, publishRejoinObservation } from "../lib/rejoinObservations";

// How often a non-terminal rejoin is read, and how many misses mean the NodeOperation never appeared.
const REJOIN_POLL_MS = 2000;
const REJOIN_MISS_LIMIT = 10;

function rejoinApiCode(reason: unknown): string {
  const body = reason instanceof ApiError ? (reason.body as { code?: unknown } | null) : null;
  return typeof body?.code === "string" ? body.code : "";
}

function makeRejoinTrack(
  clusterID: string,
  nodeName: string,
  operationName: string,
  requestID = "",
  machineName = "",
): RobotRejoinTrack {
  return { clusterID, nodeName, machineName, requestID, operationName };
}

export function useRobotRejoin({
  items,
  clusters,
  siteDataState,
  siteDataStateOf,
  now,
  zh,
  isRobotItem,
  siteNodeOf,
  admissionOf,
  labelsOf,
}: {
  items: StationItem[];
  clusters: ClusterSummary[];
  siteDataState: "loading" | "ready" | "unavailable";
  siteDataStateOf: (item: StationItem) => "loading" | "ready" | "unavailable";
  now: number;
  zh: boolean;
  isRobotItem: (item: StationItem) => boolean;
  siteNodeOf: (item: StationItem) => SiteNode | undefined;
  admissionOf: (item: StationItem) => NodeAdmission | undefined;
  labelsOf: (item: StationItem) => Record<string, string> | undefined;
}) {
  const [rejoinNotice, setRejoinNotice] = useState<Record<string, string>>({});
  const [rejoinTasks, setRejoinTasks] = useState<Record<string, RobotRejoinCardState>>({});
  const rejoinTasksRef = useRef(rejoinTasks);
  rejoinTasksRef.current = rejoinTasks;
  const zhRef = useRef(zh);
  zhRef.current = zh;
  const rejoinMisses = useRef<Record<string, number>>({});
  const rejoinStop = useRef<AbortController | null>(null);

  const rejoinActiveKey = Object.entries(rejoinTasks)
    .filter(([, task]) => task.track && rejoinBusy(task))
    .map(([key, task]) => `${key}:${task.track?.operationName}`)
    .sort()
    .join("|");

  const commitRejoin = (key: string, task: RobotRejoinCardState | undefined) => {
    if (rejoinStop.current?.signal.aborted) return;
    publishRejoinObservation(key, task ? rejoinObservation(task, zhRef.current) : undefined);
    if (task && rejoinCoarseKey(rejoinTasksRef.current[key]) === rejoinCoarseKey(task)) return;
    const next = { ...rejoinTasksRef.current };
    if (task) next[key] = task;
    else delete next[key];
    rejoinTasksRef.current = next;
    setRejoinTasks(next);
  };

  useEffect(() => {
    const controller = new AbortController();
    rejoinStop.current = controller;
    return () => {
      controller.abort();
      clearRejoinObservations();
    };
  }, []);

  useEffect(() => {
    for (const [key, task] of Object.entries(rejoinTasksRef.current)) {
      publishRejoinObservation(key, rejoinObservation(task, zh));
    }
  }, [zh]);

  // Discover again whenever the station snapshot settles.
  useEffect(() => {
    if (siteDataState === "loading" || items.length === 0 || clusters.length === 0) return;
    const controller = new AbortController();
    const discover = async () => {
      const clusterIDs = new Set<string>();
      const targets: { key: string; clusterID: string; nodeName: string }[] = [];
      for (const item of items) {
        if (!isRobotItem(item) || stationPhase(item) === "Retired") continue;
        const cluster = clusterForStation(clusters, item.metadata.namespace);
        if (!cluster) continue;
        const key = `${item.metadata.namespace}/${item.metadata.name}`;
        if (stationPhase(item) === "Bound") {
          // The robot is back: its ended rejoin is not what a later time offline is about.
          if (!rejoinBusy(rejoinTasksRef.current[key])) {
            removeRejoinTrack(window.sessionStorage, cluster.id, item.metadata.name);
            if (rejoinTasksRef.current[key]) commitRejoin(key, undefined);
          }
          continue;
        }
        targets.push({ key, clusterID: cluster.id, nodeName: item.metadata.name });
        clusterIDs.add(cluster.id);
      }
      const stored = readRejoinTracks(window.sessionStorage);
      for (const track of stored) clusterIDs.add(track.clusterID);
      const byCluster = new Map<string, NodeOperation[]>();
      await Promise.all([...clusterIDs].map(async (cid) => {
        try {
          byCluster.set(cid, await readOperationPages((pageToken) => stationsApi.listNodeOperations(cid, controller.signal, pageToken)));
        } catch {
          byCluster.set(cid, []);
        }
      }));
      await Promise.all(stored.map(async (track) => {
        if ((byCluster.get(track.clusterID) ?? []).some((op) => op.metadata.name === track.operationName)) return;
        try {
          const operation = await stationsApi.getNodeOperation(track.operationName, track.clusterID, controller.signal);
          if (!isRobotRejoinOperation(operation, track.clusterID, track.nodeName) || operation.metadata.name !== track.operationName) return;
          byCluster.set(track.clusterID, [...(byCluster.get(track.clusterID) ?? []), operation]);
        } catch {
          // The list is enough when the named task cannot be read.
        }
      }));
      if (controller.signal.aborted) return;
      const seenAt = Date.now();
      for (const target of targets) {
        const existing = rejoinTasksRef.current[target.key];
        if (existing?.error || rejoinBusy(existing)) continue;
        const track = stored.find((item) => item.clusterID === target.clusterID && item.nodeName === target.nodeName);
        const operation = pickRejoinOperation(byCluster.get(target.clusterID) ?? [], target.clusterID, target.nodeName, track?.operationName, seenAt, Boolean(track));
        if (!operation) continue;
        const adopted = track && track.operationName === operation.metadata.name
          ? track
          : makeRejoinTrack(target.clusterID, target.nodeName, operation.metadata.name, operation.spec.requestID ?? "", track?.machineName ?? "");
        writeRejoinTrack(window.sessionStorage, adopted);
        commitRejoin(target.key, { track: adopted, operation, confirmed: true });
      }
    };
    void discover();
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [siteDataState, items, clusters]);

  useEffect(() => {
    if (!rejoinActiveKey) return;
    const controller = new AbortController();
    let running = false;
    const tick = async () => {
      if (running || controller.signal.aborted) return;
      running = true;
      try {
        const active = Object.entries(rejoinTasksRef.current).filter(([, task]) => task.track && rejoinBusy(task));
        await Promise.all(active.map(async ([key, task]) => {
          const track = task.track;
          if (!track) return;
          try {
            const operation = await stationsApi.getNodeOperation(track.operationName, track.clusterID, controller.signal);
            if (controller.signal.aborted || !isRobotRejoinOperation(operation, track.clusterID, track.nodeName) || operation.metadata.name !== track.operationName) return;
            rejoinMisses.current[key] = 0;
            commitRejoin(key, { track, operation, confirmed: true });
          } catch (reason) {
            if (controller.signal.aborted || !(reason instanceof ApiError) || reason.status !== 404) return;
            const count = (rejoinMisses.current[key] ?? 0) + 1;
            rejoinMisses.current[key] = count;
            if (count !== REJOIN_MISS_LIMIT) return;
            const existing = rejoinTasksRef.current[key];
            if (!existing || existing.track?.operationName !== track.operationName || existing.confirmed) return;
            const seconds = REJOIN_MISS_LIMIT * REJOIN_POLL_MS / 1000;
            const error = zhRef.current
              ? `重接已提交，但 ${seconds} 秒内没有读到 NodeOperation ${track.operationName}。没有把它显示成进行中的阶段。可再试一次，或使用手动重新接入。`
              : `Rejoin was submitted, but NodeOperation ${track.operationName} was not readable within ${seconds}s. It is not shown as in progress. Try again, or use manual rejoin.`;
            commitRejoin(key, { ...existing, submitting: false, error });
          }
        }));
      } finally {
        running = false;
      }
    };
    const timer = window.setInterval(() => void tick(), REJOIN_POLL_MS);
    void tick();
    return () => {
      controller.abort();
      window.clearInterval(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rejoinActiveKey]);

  const rejoinAssessment = (item: StationItem) => assessRobotRejoin({
    zh,
    stationPhase: stationPhase(item),
    identityVerified: siteNodeOf(item)?.identity_verified,
    siteDataState: siteDataStateOf(item),
    admission: admissionOf(item),
  });

  const explainRobotRejoin = (item: StationItem, key: string) => {
    const assessment = rejoinAssessment(item);
    setRejoinNotice((current) => ({ ...current, [key]: `${stationRecoveryHint(item, now, zh)} ${assessment.message}` }));
  };

  const rejoinErrorText = (reason: unknown) =>
    reason instanceof Error && reason.message ? reason.message : (zhRef.current ? "重接请求失败" : "The rejoin request failed");

  // A joined robot submits one rejoin for its Machine. No confirmation and no SSH password.
  const submitRobotRejoin = (item: StationItem, key: string) => {
    if (rejoinBusy(rejoinTasksRef.current[key])) return;
    const assessment = rejoinAssessment(item);
    if (assessment.kind !== "joined-offline") {
      explainRobotRejoin(item, key);
      return;
    }
    const cluster = clusterForStation(clusters, item.metadata.namespace);
    if (!cluster) {
      setRejoinNotice((existing) => ({ ...existing, [key]: `${stationRecoveryHint(item, now, zh)} ${zh ? "没有唯一的集群记录，没有提交重接。" : "There is no single cluster record, so no rejoin was submitted."}` }));
      return;
    }
    const name = item.metadata.name;
    const signal = rejoinStop.current?.signal;
    if (!signal || signal.aborted) return;
    setRejoinNotice((existing) => {
      if (!(key in existing)) return existing;
      const next = { ...existing };
      delete next[key];
      return next;
    });
    rejoinMisses.current[key] = 0;
    commitRejoin(key, { submitting: true });
    const notSubmitted = (message: string) => zhRef.current ? `重接没有提交：${message}` : `Rejoin was not submitted: ${message}`;
    const attachActive = async () => {
      const listed = await readOperationPages((pageToken) => stationsApi.listNodeOperations(cluster.id, signal, pageToken));
      const operation = pickRejoinOperation(listed, cluster.id, name, undefined, Date.now(), false);
      if (!operation || isRejoinTerminal(operation.status?.phase)) return false;
      const track = makeRejoinTrack(cluster.id, name, operation.metadata.name, operation.spec.requestID ?? "");
      writeRejoinTrack(window.sessionStorage, track);
      rejoinMisses.current[key] = 0;
      commitRejoin(key, { track, operation, confirmed: true });
      return true;
    };
    void (async () => {
      try {
        const listed = await machinesApi.list("", signal);
        if (signal.aborted) return;
        const matches = machinesForRejoin(listed.items, cluster.id, name);
        if (matches.length !== 1) {
          if (matches.length === 0 && await attachActive()) return;
          const message = matches.length === 0
            ? (zhRef.current ? "没有找到与此集群和节点匹配的已入网 Machine。" : "No joined Machine matches this cluster and node.")
            : (zhRef.current ? "有多台 Machine 匹配此集群和节点。" : "More than one Machine matches this cluster and node.");
          commitRejoin(key, { error: notSubmitted(message) });
          return;
        }
        const machine = matches[0];
        const requestID = newRejoinRequestID();
        const model = robotModelForRejoin(labelsOf(item)?.["rlark.io/robot-model"]);
        const accepted = await machinesApi.rejoin(machine.name, { cluster_id: cluster.id, request_id: requestID, ...(model ? { robot_model: model } : {}) }, signal);
        if (signal.aborted) return;
        if (!isRobotRejoinOperation(accepted, cluster.id, name)) {
          if (await attachActive()) return;
          commitRejoin(key, { error: notSubmitted(zhRef.current ? "重接响应与此集群或节点不符，没有采用。" : "The rejoin response does not match this cluster or node, so it was not used.") });
          return;
        }
        const track = makeRejoinTrack(cluster.id, name, accepted.metadata.name, requestID, machine.name);
        writeRejoinTrack(window.sessionStorage, track);
        rejoinMisses.current[key] = 0;
        // The 202 body is a sketch with phase Pending. The poll reads the real NodeOperation before any phase is shown.
        commitRejoin(key, { track, confirmed: false });
      } catch (reason) {
        if (signal.aborted) return;
        const code = rejoinApiCode(reason);
        if (code === "REJOIN_IN_PROGRESS" || code === "JOIN_IN_PROGRESS" || code === "MACHINE_NOT_JOINED") {
          try {
            if (await attachActive()) return;
          } catch {
            // Fall through to the error already returned by the submit.
          }
        }
        commitRejoin(key, { error: notSubmitted(rejoinErrorText(reason)) });
      }
    })();
  };

  return { rejoinNotice, rejoinTasks, submitRobotRejoin };
}
