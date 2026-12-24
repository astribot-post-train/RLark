import { useEffect, useMemo, useState } from "react";
import type { ClusterSummary } from "../../types";
import { nodeAdmissionsApi } from "../joiningApi";
import type { NodeAdmission } from "../lib/siteNodeDisplay";

export function useStationAdmissions({
  clusters,
  clusterID,
  admissionsScope,
}: {
  clusters: ClusterSummary[];
  clusterID: string;
  admissionsScope: string;
}) {
  const [admissions, setAdmissions] = useState<NodeAdmission[]>([]);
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
    void Promise.allSettled(
      targets.map((cluster) => nodeAdmissionsApi.list(cluster.id, signal)),
    ).then((results) => {
      if (signal.aborted) return;
      const fresh: NodeAdmission[] = [];
      let failure = "";
      const refreshed = new Set<string>();
      results.forEach((result, index) => {
        if (result.status === "fulfilled") {
          refreshed.add(targets[index].id);
          fresh.push(...result.value.items);
        } else {
          failure = (result.reason as Error).message;
        }
      });
      setAdmissions((current) => [
        ...current.filter((entry) => !refreshed.has(entry.cluster_id)),
        ...fresh,
      ]);
      setAdmissionError(failure);
      setAdmissionsLoading(false);
    });
    return () => controller.abort();
  }, [admissionsScope, clusterID, clusters]);

  const admissionsByKey = useMemo(
    () =>
      new Map(admissions.map((entry) => [`${entry.cluster_id}/${entry.node_name}`, entry])),
    [admissions],
  );

  return { admissions, admissionsLoading, admissionError, admissionsByKey };
}
