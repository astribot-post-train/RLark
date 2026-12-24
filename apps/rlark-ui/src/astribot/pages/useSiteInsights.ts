import { useCallback, useMemo, useRef, useState } from "react";
import { clustersApi } from "../../backend";
import type { ClusterSummary } from "../../types";
import { machinesApi, siteNodesApi, type SiteNetworkView } from "../api";
import { bilingual } from "../i18n";
import { publishedCameras } from "../lib/cameras";
import { keepUnread, readByCluster } from "../lib/clusterReads";
import { siteDisplay } from "../lib/siteNetwork";
import type { SiteNode } from "../lib/siteNodeDisplay";
import { type Machine, seenTime } from "../lib/machine.js";
import { robotPowerState, isRobotNode } from "../lib/robotPower.js";

export type ScanEventTone = "ok" | "warn" | "bad" | "info";
export type ScanEvent = { at: string; text: string; tone: ScanEventTone };

const shownEvents = 6;

function countPower(robots: SiteNode[]) {
  const counts = { ready: 0, fault: 0, other: 0 };
  for (const robot of robots) {
    const state = robotPowerState(robot.labels);
    if (state === "ready") counts.ready += 1;
    else if (state === "fault" || state === "estop") counts.fault += 1;
    else counts.other += 1;
  }
  return counts;
}

function countCameras(robots: SiteNode[]) {
  const cameras = robots.flatMap((robot) =>
    Object.values(publishedCameras(robot.cameras)?.cameras ?? {}).filter(Boolean),
  );
  return { ok: cameras.filter((camera) => camera.state === "ok").length, total: cameras.length };
}

function machineTone(machine: Machine): ScanEventTone {
  if (machine.joining) return "info";
  return machine.problem ? "warn" : "ok";
}

// The Gateway leaves the time out for a machine that no hub has seen.
const isSeen = (machine: Machine): machine is Machine & { last_seen: string } => Boolean(machine.last_seen);

function discoveryEvents(machines: Machine[], now: number, zh: boolean): ScanEvent[] {
  const t = bilingual(zh);
  return machines
    .filter(isSeen)
    .sort((a, b) => b.last_seen.localeCompare(a.last_seen))
    .slice(0, shownEvents)
    .map((machine) => ({
      at: seenTime(machine.last_seen, now),
      text: `${machine.site || t("站点", "Site")} ${t("发现", "found")} ${machine.serial || machine.address || machine.name}`,
      tone: machineTone(machine),
    }));
}

// What the page last read of the sites. A failed read keeps the values read before and is named in error.
function useSiteReadings(zh: boolean) {
  // Undefined until read once.
  const [machines, setMachines] = useState<Machine[]>();
  const [nodesByCluster, setNodesByCluster] = useState<Record<string, SiteNode[]>>({});
  const [clusterDisplayNames, setClusterDisplayNames] = useState<Record<string, string>>({});
  const [error, setError] = useState("");
  const requestRef = useRef(0);

  const loadInsights = useCallback(async (view: SiteNetworkView) => {
    const t = bilingual(zh);
    const request = ++requestRef.current;
    const clusterIDs = [...new Set(view.sites.flatMap((site) => site.clusters))];
    const [[machineResult, clusterResult], nodeRead] = await Promise.all([
      Promise.allSettled([machinesApi.list(), clustersApi.list<ClusterSummary>()]),
      readByCluster(clusterIDs, (cluster) => siteNodesApi.list(cluster)),
    ]);
    if (request !== requestRef.current) return;
    const failures: string[] = [];
    const failed = (what: string, message: string) => failures.push(`${what}: ${message}`);

    if (machineResult.status === "fulfilled") setMachines(machineResult.value.items);
    else failed(t("机器列表", "machines"), (machineResult.reason as Error).message);

    if (clusterResult.status === "fulfilled") {
      const named = clusterResult.value.filter((cluster) => cluster.name);
      setClusterDisplayNames(Object.fromEntries(named.map(({ id, name }) => [id, name])));
    } else failed(t("集群名称", "cluster names"), (clusterResult.reason as Error).message);

    for (const { clusterID, message } of nodeRead.failures) {
      failed(t(`${clusterID} 的场站节点`, `site nodes of ${clusterID}`), message);
    }
    setNodesByCluster((current) => keepUnread(current, clusterIDs, nodeRead.read));
    setError(failures.join(t("；", "; ")));
  }, [zh]);

  return { machines, nodesByCluster, clusterDisplayNames, error, loadInsights };
}

export function useSiteInsights(
  { sites }: SiteNetworkView,
  hubsBySite: Map<string, number>,
  savedEvents: ScanEvent[],
  zh: boolean,
) {
  const { machines: readMachines, nodesByCluster, ...readings } = useSiteReadings(zh);
  const machines = readMachines ?? [];
  const seenTimes = machines.filter(isSeen).map((machine) => machine.last_seen).sort();
  const now = Date.now();

  const siteLoad = sites.map((site) => ({
    name: site.name,
    title: siteDisplay(site, readings.clusterDisplayNames).title,
    count: machines.filter((machine) => machine.site === site.name).length,
    hubs: hubsBySite.get(site.name) ?? 0,
  }));
  const siteNodes = useMemo(() => Object.values(nodesByCluster).flat(), [nodesByCluster]);
  const siteOnline = sites
    .filter((site) => site.clusters.some((id) => id in nodesByCluster))
    .map((site) => {
      const nodes = siteNodes.filter((node) => site.clusters.includes(node.cluster_id));
      return { name: site.name, online: nodes.filter((node) => node.online).length, total: nodes.length };
    });

  // The cameras of every robot are parsed again only when the nodes were read again.
  const { robots, power, cameraStats } = useMemo(() => {
    const robots = siteNodes.filter((node) => isRobotNode(node.labels));
    return { robots, power: countPower(robots), cameraStats: countCameras(robots) };
  }, [siteNodes]);

  return {
    ...readings,
    machinesRead: Boolean(readMachines),
    nodesRead: Object.keys(nodesByCluster).length > 0,
    now,
    siteLoad,
    maxLoad: Math.max(1, ...siteLoad.map((item) => item.count)),
    latestSeen: seenTimes.at(-1),
    robots,
    robotsOnline: robots.filter((node) => node.online).length,
    power,
    cameraStats,
    siteOnline,
    joining: machines.filter((machine) => machine.joining).length,
    eventItems: [...savedEvents, ...discoveryEvents(machines, now, zh)].slice(0, shownEvents),
  };
}
