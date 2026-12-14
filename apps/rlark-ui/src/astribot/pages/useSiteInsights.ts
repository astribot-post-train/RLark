import { useCallback, useMemo, useRef, useState } from "react";
import { clustersApi } from "../../backend";
import type { ClusterSummary } from "../../types";
import { machinesApi, siteNodesApi, type SiteNetworkView } from "../api";
import { publishedCameras } from "../lib/cameras";
import { siteDisplay } from "../lib/siteNetwork";
import {type SiteNode} from "../lib/siteNodeDisplay";
import {type Machine} from "../lib/machine.js";
import {seenTime} from "../lib/machine.js";
import {robotPowerState} from "../lib/robotPower.js";
import {isRobotNode} from "../lib/robotPower.js";

export type ScanEventTone = "ok" | "warn" | "bad" | "info";
export type ScanEvent = { at: string; text: string; tone: ScanEventTone };

export function useSiteInsights(
  data: SiteNetworkView | undefined,
  hubsBySite: Map<string, number>,
  savedEvents: ScanEvent[],
  zh: boolean,
) {
  const [machines, setMachines] = useState<Machine[]>([]);
  const [siteNodes, setSiteNodes] = useState<SiteNode[]>([]);
  const [clusterDisplayNames, setClusterDisplayNames] = useState<Record<string, string>>({});
  const [loaded, setLoaded] = useState(false);
  const requestRef = useRef(0);

  const loadInsights = useCallback(async (view: SiteNetworkView) => {
    const request = ++requestRef.current;
    const clusterIDs = [...new Set(view.sites.flatMap((site) => site.clusters))];
    const [machineResult, nodeResults, clusterSummaries] = await Promise.all([
      machinesApi.list().catch(() => ({ items: [] as Machine[], classes: {} })),
      Promise.all(clusterIDs.map((cluster) => siteNodesApi.list(cluster).catch(() => ({ items: [] as SiteNode[] })))),
      clustersApi.list<ClusterSummary>().catch(() => [] as ClusterSummary[]),
    ]);
    if (request !== requestRef.current) return;
    setMachines(machineResult.items);
    setSiteNodes(nodeResults.flatMap((result) => result.items));
    setClusterDisplayNames(
      Object.fromEntries(
        clusterSummaries
          .map((cluster) => [cluster.id, cluster.name] as const)
          .filter(([, name]) => Boolean(name)),
      ),
    );
    setLoaded(true);
  }, []);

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
      (data?.sites ?? []).map((site) => {
        const nodes = siteNodes.filter((node) => site.clusters.includes(node.cluster_id));
        return { name: site.name, online: nodes.filter((node) => node.online).length, total: nodes.length };
      }),
    [data, siteNodes],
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
    loaded,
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
