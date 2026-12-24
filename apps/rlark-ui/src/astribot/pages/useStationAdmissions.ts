import { useEffect, useMemo, useState } from "react";
import type { ClusterSummary } from "../../types";
import { nodeAdmissionsApi } from "../api";
import type { NodeAdmission } from "../lib/siteNodeDisplay";
import { clusterNodeKey } from "../lib/stationKeys";

async function readAdmissions(targets: ClusterSummary[], signal: AbortSignal) {
  const results = await Promise.allSettled(
    targets.map((cluster) => nodeAdmissionsApi.list(cluster.id, signal)),
  );
  const fresh: NodeAdmission[] = [];
  const refreshed = new Set<string>();
  let failure = "";
  results.forEach((result, index) => {
    if (result.status === "fulfilled") {
      refreshed.add(targets[index].id);
      fresh.push(...result.value.items);
    } else {
      failure = (result.reason as Error).message;
    }
  });
  return { fresh, refreshed, failure };
}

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
    void readAdmissions(targets, signal).then(({ fresh, refreshed, failure }) => {
      if (signal.aborted) return;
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
      new Map(
        admissions.map((entry) => [clusterNodeKey(entry.cluster_id, entry.node_name), entry]),
      ),
    [admissions],
  );

  return { admissions, admissionsLoading, admissionError, admissionsByKey };
}
