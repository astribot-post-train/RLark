import { useCallback, useEffect, useState } from "react";
import { useAutoRefresh } from "../../hooks";
import { machinesApi, nodeJoinsApi } from "../joiningApi";
import { useDiscoveryScan } from "../components/DiscoveryScan";
import { useKeptReads } from "../components/useKeptReads";
import type { MachineList } from "../lib/machine.js";
import { machineJoinProgress } from "../lib/machineJoin";
import { manualJoinRows, scanJoinMachines } from "../lib/machineSelection";
import type { NodeJoin } from "../lib/nodeJoin";

// The list is undefined until read once.
type Reads = { list?: MachineList; joins: NodeJoin[] };

// The machines of a site that are not in the cluster: those its scan found and those joined over SSH by address.
export function useUnjoinedMachines({
  clusterID,
  site,
  zh,
}: {
  clusterID: string;
  site: string;
  zh: boolean;
}) {
  const [now, setNow] = useState(Date.now);
  const { values, failures, load: loadReads } = useKeptReads<Reads>({ joins: [] });
  const { list, joins } = values;

  const load = useCallback(() => {
    setNow(Date.now());
    return loadReads({ list: machinesApi.list(site), joins: nodeJoinsApi.list(clusterID) });
  }, [clusterID, site, loadReads]);

  const discovery = useDiscoveryScan(site, zh);
  const scanID = discovery.scan?.id;
  const scanPhase = discovery.scan?.phase;
  useEffect(() => {
    if (scanID && scanPhase !== "Running") void load();
  }, [scanID, scanPhase, load]);

  const joining = machineJoinProgress(list?.items ?? [], clusterID, now, zh).running > 0;
  const joinRunning = joins.some((join) => join.status?.phase === "Running");
  useAutoRefresh(load, joining || joinRunning ? 3000 : 10000, [
    joining,
    joinRunning,
    site,
    clusterID,
  ]);

  const scanned = scanJoinMachines(list?.items ?? [], clusterID, now, scanID);
  const manual = manualJoinRows(joins, scanned, zh);
  return { list, now, error: failures[0]?.message ?? "", load, discovery, scanned, manual };
}
