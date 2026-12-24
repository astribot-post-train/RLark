import { useCallback, useEffect, useRef, useState } from "react";
import { useAutoRefresh } from "../../hooks";
import { machinesApi, nodeJoinsApi } from "../api";
import { useDiscoveryScan } from "../components/DiscoveryScan";
import { scanJoinMachines, type MachineList } from "../lib/machine.js";
import { machineJoinProgress } from "../lib/machineJoin";
import { manualJoinRows } from "../lib/machineSelection";
import type { NodeJoin } from "../lib/nodeJoin";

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
  const [list, setList] = useState<MachineList>();
  const [joins, setJoins] = useState<NodeJoin[]>([]);
  const [now, setNow] = useState(Date.now);
  const [error, setError] = useState("");
  const listRequest = useRef(0);

  const load = useCallback(async () => {
    const request = ++listRequest.current;
    setNow(Date.now());
    const [machineResult, joinResult] = await Promise.allSettled([
      machinesApi.list(site),
      nodeJoinsApi.list(clusterID),
    ]);
    if (request !== listRequest.current) return;
    if (machineResult.status === "fulfilled") {
      setList(machineResult.value);
      setError("");
    }
    if (joinResult.status === "fulfilled") setJoins(joinResult.value);
    const failed = [machineResult, joinResult].find((r) => r.status === "rejected");
    if (failed?.status === "rejected") setError((failed.reason as Error).message);
  }, [clusterID, site]);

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
  return { list, now, error, load, discovery, scanned, manual };
}
