import { useEffect, useMemo, useState } from "react";
import type { ClusterSummary } from "../../types";
import { nodeAdmissionsApi } from "../joiningApi";
import { readByCluster } from "../lib/clusterReads";
import type { NodeAdmission } from "../lib/siteNodeDisplay";
import { clusterNodeKey } from "../lib/stationKeys";

export function useStationAdmissions({
  clusters,
  clusterID,
  admissionsScope,
}: {
  clusters: ClusterSummary[];
  clusterID: string;
  admissionsScope: string;
}) {
  const [admissionsByCluster, setAdmissionsByCluster] = useState<Record<string, NodeAdmission[]>>({});
  const [admissionsLoading, setAdmissionsLoading] = useState(false);
  const [admissionError, setAdmissionError] = useState("");

  useEffect(() => {
    if (!admissionsScope) {
      setAdmissionsLoading(false);
      return;
    }
    const controller = new AbortController();
    const { signal } = controller;
    const targets = clusters.filter(
      (cluster) =>
        !cluster.agentNamespaceConflict &&
        (admissionsScope === "*"
          ? !clusterID || cluster.id === clusterID
          : cluster.id === admissionsScope),
    );
    setAdmissionsLoading(true);
    setAdmissionError("");
    void readByCluster(
      targets.map(({ id }) => id),
      (id) => nodeAdmissionsApi.list(id, signal),
    ).then(({ read, failures }) => {
      if (signal.aborted) return;
      setAdmissionsByCluster((current) => ({ ...current, ...read }));
      setAdmissionError(failures.at(-1)?.message ?? "");
      setAdmissionsLoading(false);
    });
    return () => controller.abort();
  }, [admissionsScope, clusterID, clusters]);

  const admissions = useMemo(() => Object.values(admissionsByCluster).flat(), [admissionsByCluster]);
  const admissionsByKey = useMemo(
    () =>
      new Map(
        admissions.map((entry) => [clusterNodeKey(entry.cluster_id, entry.node_name), entry]),
      ),
    [admissions],
  );

  return { admissions, admissionsLoading, admissionError, admissionsByKey };
}
