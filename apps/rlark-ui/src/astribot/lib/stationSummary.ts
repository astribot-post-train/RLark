import type { StationClusterSummary, StationSummary } from "../api";
import { isRobotNode } from "./robotPower.js";
import { stationPhase, type StationPhase } from "./stationDisplay.js";
import type { FleetStation, StationFleetMeta } from "./stationFleet.js";

// The page counts robots whose record is away while they change hands, which the Gateway does not have: a server
// summary that misses some of them gives way to the page's own.
export function selectFleetSummary(
  server: StationSummary | undefined,
  local: StationSummary,
): StationSummary {
  return server && server.total >= local.total && server.robots >= local.robots
    ? server
    : local;
}

const isRobot = (labels: Record<string, string> = {}) =>
  isRobotNode(labels) ||
  Boolean(labels["rlark.io/robot-id"]) ||
  labels["rlark.io/node-category"] === "robot";

function addToCluster(
  cluster: StationClusterSummary,
  item: FleetStation,
  phase: StationPhase,
  meta: StationFleetMeta,
) {
  cluster.total++;
  cluster.robots += Number(isRobot(item.labels));
  cluster.bound += Number(phase === "Bound");
  cluster.offline += Number(phase === "Offline");
  cluster.conflict += Number(phase === "Conflict");
  cluster.alerts += Number(meta.alertSeverity > 0);
  cluster.driverReady += Number(meta.driverReady);
  cluster.cameraFault += Number(meta.cameraFault);
}

export function computeFleetSummary(
  items: FleetStation[],
  metaOf: (item: FleetStation) => StationFleetMeta,
): StationSummary {
  const byPhase = { Bound: 0, Offline: 0, Conflict: 0, Retired: 0, Unknown: 0 };
  const byCluster = new Map<string, StationClusterSummary>();
  for (const item of items) {
    const phase = stationPhase(item);
    byPhase[phase]++;
    const namespace = item.metadata.namespace;
    const clusterId = item.clusterID ?? namespace;
    const cluster = byCluster.get(clusterId) ?? {
      clusterId,
      namespace,
      total: 0,
      robots: 0,
      bound: 0,
      offline: 0,
      conflict: 0,
      alerts: 0,
      driverReady: 0,
      cameraFault: 0,
    };
    addToCluster(cluster, item, phase, metaOf(item));
    byCluster.set(clusterId, cluster);
  }
  const clusters = [...byCluster.values()].sort((a, b) => a.clusterId.localeCompare(b.clusterId));
  const count = (key: "robots" | "alerts" | "driverReady" | "cameraFault") =>
    clusters.reduce((sum, cluster) => sum + cluster[key], 0);
  const robots = count("robots");
  return {
    total: items.length,
    robots,
    otherNodes: items.length - robots,
    byPhase,
    alerts: count("alerts"),
    driverReady: count("driverReady"),
    cameraFault: count("cameraFault"),
    occupied: items.filter((item) => metaOf(item).occupied).length,
    clusters,
  };
}
