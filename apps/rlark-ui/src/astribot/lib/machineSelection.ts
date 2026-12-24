import { bilingual } from "../i18n.js";
import { machineUnseen, type Machine } from "./machine.js";
import { joinStageLabel, type NodeJoin } from "./nodeJoin.js";

export type MachineSource = "all" | "scanned" | "manual";
export interface MachineFilter {
  source: MachineSource;
  kind: "all" | Machine["machine_type"];
  query: string;
}

// A machine that joins over SSH by its address, as its NodeJoin tells it.
export type ManualJoinRow = {
  record: string;
  name: string;
  address: string;
  user: string;
  phase: string;
  stage: string;
};

export function machineKindLabel(kind: Machine["machine_type"], zh: boolean) {
  const t = bilingual(zh);
  return {
    Robot: t("机器人", "Robot"),
    Server: t("服务器", "Server"),
    Unknown: t("类型待确认", "Unclassified"),
  }[kind];
}

export const joiningCluster = (machine: Machine, clusterID: string) =>
  machine.joining && machine.admit_cluster_id === clusterID;

// The machines the "add node" list of a cluster shows: every one that is not a node yet and is not being joined to
// this cluster (those are in its join progress), the ones that can be ticked first, and among them the newest
// sighting first.
export function unjoinedMachines(machines: Machine[], clusterID: string): Machine[] {
  return machines
    .filter((machine) => machine.phase !== "Joined" && !joiningCluster(machine, clusterID))
    .sort(
      (a, b) =>
        Number(b.admissible) - Number(a.admissible) ||
        (b.last_seen ?? "").localeCompare(a.last_seen ?? ""),
    );
}

// Those of them this scan found and a hub still sees, then the ones being joined to the cluster.
export function scanJoinMachines(
  machines: Machine[],
  clusterID: string,
  now: number,
  scanID?: string,
): Machine[] {
  const found = (machine: Machine) =>
    scanID && machine.discovery_scan_id === scanID && !machineUnseen(machine, now);
  return [
    ...unjoinedMachines(machines, clusterID).filter(found),
    ...machines.filter((machine) => joiningCluster(machine, clusterID)),
  ];
}

export const canJoinCluster = (machine: Machine, clusterID: string) =>
  machine.admissible && !joiningCluster(machine, clusterID);

// Whether the machine is still the one that was chosen: found by the same scan, seen since, and at the same address
// with the same SSH host key.
export function stillJoinable(
  chosen: Machine,
  current: Machine | undefined,
  clusterID: string,
  scanID: string | undefined,
  now: number,
) {
  if (!current || !scanID) return false;
  return (
    canJoinCluster(current, clusterID) &&
    current.discovery_scan_id === scanID &&
    !machineUnseen(current, now) &&
    current.address === chosen.address &&
    current.port === chosen.port &&
    current.host_key === chosen.host_key
  );
}

// A scanned server joins over SSH too: its operation is then its NodeJoin's name.
export const isJoinOf = (join: NodeJoin, machine: Machine) =>
  join.metadata.name === machine.operation;

// The unfinished SSH joins, but for those a scanned machine shows as its own. Once a join stops, only its own row
// tells the stage and opens the record.
export const manualJoinRows = (
  joins: NodeJoin[],
  scanned: Machine[],
  zh: boolean,
): ManualJoinRow[] =>
  joins
    .filter((join) => join.status?.phase !== "Succeeded")
    .filter((join) => !scanned.some((machine) => machine.joining && isJoinOf(join, machine)))
    .map((join) => ({
      record: join.metadata.name,
      name: join.spec.nodeName || join.spec.machine.address,
      address: join.spec.machine.address,
      user: join.spec.machine.user,
      phase: join.status?.phase ?? "Running",
      stage: join.status?.stage ? joinStageLabel(join.status.stage, zh ? "zh" : "en") : "",
    }));

export function filterMachines(
  scanned: Machine[],
  manual: ManualJoinRow[],
  { source, kind, query }: MachineFilter,
) {
  const search = query.trim().toLocaleLowerCase();
  const matches = (values: Array<string | undefined>) =>
    values.some((value) => value?.toLocaleLowerCase().includes(search));
  const matchesMachine = (machine: Machine) =>
    (kind === "all" || machine.machine_type === kind) &&
    matches([
      machine.body_serial,
      machine.serial,
      machine.mac,
      machine.host_key,
      machine.name,
      machine.node_class,
      machine.site,
      machine.address,
      machine.node_name,
    ]);
  return {
    scanned: source === "manual" ? [] : scanned.filter(matchesMachine),
    manual:
      source === "scanned"
        ? []
        : manual.filter((item) => matches([item.name, item.address, item.user, item.stage])),
  };
}

// The labels typed for the chosen machines that differ from what their class gives.
export const labelOverrides = (labels: Record<string, string>, choices: Record<string, string>) =>
  Object.fromEntries(
    Object.entries(labels)
      .map(([key, value]) => [key, value.trim()])
      .filter(([key, value]) => key in choices && value && value !== choices[key]),
  );
