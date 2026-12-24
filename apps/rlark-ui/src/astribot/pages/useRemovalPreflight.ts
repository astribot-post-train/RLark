import { useState } from "react";
import { clustersApi, podsApi } from "../../backend";
import type { ClusterSummary, CRDNode } from "../../types";
import { machinesApi, stationsApi } from "../api";
import { useAbortableRead } from "../components/useAbortableRead";
import { bilingual } from "../i18n";
import { unseenMachineOf } from "../lib/machine";
import { podsToStop, verifiedNodeUID } from "../lib/nodeRemoval";

export interface RemovalTarget {
  cluster: ClusterSummary;
  // The verified Kubernetes Node UID; empty, the node is removed by its name.
  nodeUID: string;
  pods: string[];
  // Set when no site Hub sees the machine's entry any more: when it was last seen, "" when that is not known.
  unseen?: string;
}

async function readRemovalTarget(
  namespace: string,
  nodeName: string,
  zh: boolean,
): Promise<RemovalTarget> {
  const clusters = await clustersApi.list<ClusterSummary>();
  const cluster = clusters.find((item) => item.agentNamespace === namespace);
  if (!cluster) {
    throw new Error(
      bilingual(zh)(
        `找不到命名空间 ${namespace} 的集群`,
        `No cluster has namespace ${namespace}`,
      ),
    );
  }
  const [stations, nodePods, machines] = await Promise.all([
    stationsApi.list({ cluster_id: cluster.id, limit: "500" }),
    podsApi.list(),
    machinesApi.list(),
  ]);
  const unseen = unseenMachineOf(machines.items, cluster.id, nodeName, Date.now());
  return {
    cluster,
    nodeUID: verifiedNodeUID(stations.items, namespace, nodeName),
    pods: podsToStop(nodePods, namespace, nodeName),
    unseen: unseen && (unseen.last_seen ?? ""),
  };
}

// What removing the node would touch, read before it can be confirmed. There is no target while a read runs or after
// one failed, and an answer that a newer read has overtaken is dropped: a removal never goes to an outdated target.
export function useRemovalPreflight(node: CRDNode, zh: boolean) {
  const nodeName = node.metadata.name;
  const namespace = node.metadata.namespace ?? "";
  const [target, setTarget] = useState<RemovalTarget | null>(null);
  const { loading, error, reload } = useAbortableRead(
    async (signal) => {
      setTarget(null);
      const latest = await readRemovalTarget(namespace, nodeName, zh);
      if (!signal.aborted) setTarget(latest);
    },
    [namespace, nodeName, zh],
    { errorText: (reason) => (reason as Error).message },
  );
  return { target, loading, error, retry: reload };
}
