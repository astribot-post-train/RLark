import { useCallback, useMemo, useRef, useState } from "react";
import { clustersApi } from "../../backend";
import type { ClusterSummary } from "../../types";
import { machinesApi, siteNodesApi, type SiteNetworkView } from "../api";
import { publishedCameras } from "../lib/cameras";
import { siteDisplay } from "../lib/siteNetwork";
import {type SiteNode} from "../lib/siteNodeDisplay";
import { type Machine, seenTime } from "../lib/machine.js";
import { robotPowerState, isRobotNode } from "../lib/robotPower.js";

export type ScanEventTone = "ok" | "warn" | "bad" | "info";
export type ScanEvent = { at: string; text: string; tone: ScanEventTone };

export function useSiteInsights(
  data: SiteNetworkView | undefined,
  hubsBySite: Map<string, number>,
  savedEvents: ScanEvent[],
  zh: boolean,
) {
  // Undefined until read once; a failed read keeps the values read before and is named in error.
  const [readMachines, setMachines] = useState<Machine[]>();
  const [nodesByCluster, setNodesByCluster] = useState<Record<string, SiteNode[]>>({});
  const [clusterDisplayNames, setClusterDisplayNames] = useState<Record<string, string>>({});
  const [error, setError] = useState("");
  const requestRef = useRef(0);

  const loadInsights = useCallback(async (view: SiteNetworkView) => {
    const request = ++requestRef.current;
    const clusterIDs = [...new Set(view.sites.flatMap((site) => site.clusters))];
    const [[machineResult, clusterResult], nodeResults] = await Promise.all([
      Promise.allSettled([machinesApi.list(), clustersApi.list<ClusterSummary>()]),
      Promise.allSettled(clusterIDs.map((cluster) => siteNodesApi.list(cluster))),
    ]);
    if (request !== requestRef.current) return;
    const failures: string[] = [];
    const failed = (what: string, reason: unknown) => failures.push(`${what}: ${(reason as Error).message}`);
    if (machineResult.status === "fulfilled") setMachines(machineResult.value.items);
    else failed(zh ? "机器列表" : "machines", machineResult.reason);
    if (clusterResult.status === "fulfilled") {
      setClusterDisplayNames(
        Object.fromEntries(
          clusterResult.value
            .map((cluster) => [cluster.id, cluster.name] as const)
            .filter(([, name]) => Boolean(name)),
        ),
      );
    } else failed(zh ? "集群名称" : "cluster names", clusterResult.reason);
    const nodes: Record<string, SiteNode[]> = {};
    nodeResults.forEach((result, index) => {
      if (result.status === "fulfilled") nodes[clusterIDs[index]] = result.value.items;
      else failed(zh ? `${clusterIDs[index]} 的场站节点` : `site nodes of ${clusterIDs[index]}`, result.reason);
    });
    setNodesByCluster((current) =>
      Object.fromEntries(
        clusterIDs.flatMap((id) => {
          const known = nodes[id] ?? current[id];
          return known ? [[id, known]] : [];
        }),
      ),
    );
    setError(failures.join(zh ? "；" : "; "));
  }, [zh]);
  const machines = useMemo(() => readMachines ?? [], [readMachines]);
  const siteNodes = useMemo(() => Object.values(nodesByCluster).flat(), [nodesByCluster]);

  const now = Date.now();
  const siteLoad = useMemo(
    () =>
      (data?.sites ?? []).map((site) => ({
        name: site.name,
        title: siteDisplay(site, clusterDisplayNames).title,
        count: machines.filter((machine) => machine.site === site.name).length,
        hubs: hubsBySite.get(site.name) ?? 0,
      })),
    [data, machines, clusterDisplayNames, hubsBySite],
  );
  const maxLoad = Math.max(1, ...siteLoad.map((item) => item.count));
  const seenValues = machines.map((m) => m.last_seen).filter((v): v is string => Boolean(v)).sort();
  const latestSeen = seenValues[seenValues.length - 1];
  const robots = useMemo(() => siteNodes.filter((node) => isRobotNode(node.labels)), [siteNodes]);
  const robotsOnline = robots.filter((node) => node.online).length;

  const power = useMemo(() => {
    const counts = { ready: 0, fault: 0, other: 0 };
    for (const robot of robots) {
      const state = robotPowerState(robot.labels);
      if (state === "ready") counts.ready += 1;
      else if (state === "fault" || state === "estop") counts.fault += 1;
      else counts.other += 1;
    }
    return counts;
  }, [robots]);

  const cameraStats = useMemo(() => {
    let ok = 0;
    let total = 0;
    for (const robot of robots) {
      let report;
      try {
        report = publishedCameras(robot.cameras);
      } catch {
        report = undefined;
      }
      if (!report) continue;
      for (const camera of Object.values(report.cameras)) {
        if (!camera) continue;
        total += 1;
        if (camera.state === "ok") ok += 1;
      }
    }
    return { ok, total };
  }, [robots]);

  const siteOnline = useMemo(
    () =>
      (data?.sites ?? []).filter((site) => site.clusters.some((id) => id in nodesByCluster)).map((site) => {
        const nodes = siteNodes.filter((node) => site.clusters.includes(node.cluster_id));
        return { name: site.name, online: nodes.filter((node) => node.online).length, total: nodes.length };
      }),
    [data, siteNodes, nodesByCluster],
  );

  const joining = machines.filter((machine) => machine.joining).length;
  const eventItems = useMemo<ScanEvent[]>(() => {
    const discovered = machines
      .filter((machine) => machine.last_seen)
      .sort((a, b) => (b.last_seen ?? "").localeCompare(a.last_seen ?? ""))
      .slice(0, 6)
      .map((machine) => ({
        at: seenTime(machine.last_seen, now),
        text: `${machine.site || (zh ? "站点" : "Site")} ${zh ? "发现" : "found"} ${machine.serial || machine.address || machine.name}`,
        tone: (machine.joining ? "info" : machine.problem ? "warn" : "ok") as ScanEventTone,
      }));
    return [...savedEvents, ...discovered].slice(0, 6);
  }, [machines, savedEvents, now, zh]);

  return {
    error,
    machinesRead: Boolean(readMachines),
    nodesRead: Object.keys(nodesByCluster).length > 0,
    now,
    clusterDisplayNames,
    siteLoad,
    maxLoad,
    latestSeen,
    robots,
    robotsOnline,
    power,
    cameraStats,
    siteOnline,
    joining,
    eventItems,
    loadInsights,
  };
}
