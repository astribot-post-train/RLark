import { useEffect, useMemo, useState } from "react";
import { requestJson, withQuery } from "../../api";
import { clustersApi } from "../../backend";
import { siteNodesApi } from "../api";
import type { ClusterSummary, CRDNode } from "../../types";
import { forEachLimited } from "../lib/forEachLimited";
import type { NodeNetworkDisplay, SiteNodeLinks } from "../lib/nodeNetwork";
import { nodeSelfLink } from "../lib/nodeSelfLink";
import { clusterForStation } from "../lib/stationDisplay";
import { keyOf } from "../lib/stationKeys";

type Summary = Omit<NonNullable<NodeNetworkDisplay["wireguard"]>, "state"> & {
  state: "current" | "stale" | "unreported";
};

const unavailable: NodeNetworkDisplay = { wireguard: { state: "unavailable" } };

async function readNetwork(
  clusterID: string | undefined,
  name: string,
  signal: AbortSignal,
): Promise<NodeNetworkDisplay> {
  if (!clusterID) return unavailable;
  const path = withQuery(`/api/v1/node-networks/${encodeURIComponent(name)}`, { cluster_id: clusterID });
  try {
    const summary = await requestJson<Summary>(path, { signal });
    return summary.state === "unreported" ? {} : { wireguard: summary as NodeNetworkDisplay["wireguard"] };
  } catch {
    return unavailable;
  }
}

async function readSites(clusterID: string, signal: AbortSignal): Promise<[name: string, site: SiteNodeLinks][]> {
  const { items } = await siteNodesApi.list(clusterID, signal).catch(() => ({ items: [] }));
  return items.map((item) => [
    item.node_name,
    {
      online: item.online,
      links: item.network?.links ?? [],
      summary: item.network?.link_summary ?? "",
      self: nodeSelfLink(item.link),
      clock: item.clock,
    },
  ]);
}

async function readNetworks(targets: [namespace: string, name: string][], signal: AbortSignal) {
  const clusters = await clustersApi.list<ClusterSummary>().catch(() => []);
  const clusterOf = (namespace: string) => clusterForStation(clusters, namespace)?.id;
  const networks: Record<string, NodeNetworkDisplay> = {};
  const sites: Record<string, SiteNodeLinks> = {};
  const readNode = async ([namespace, name]: [string, string]) => {
    networks[keyOf({ metadata: { namespace, name } })] = await readNetwork(clusterOf(namespace), name, signal);
  };
  const readNamespace = async (namespace: string) => {
    const clusterID = clusterOf(namespace);
    if (!clusterID) return;
    for (const [name, site] of await readSites(clusterID, signal))
      sites[keyOf({ metadata: { namespace, name } })] = site;
  };
  await Promise.all([
    forEachLimited(targets, 6, signal, readNode),
    ...[...new Set(targets.map(([namespace]) => namespace))].map(readNamespace),
  ]);
  for (const [key, site] of Object.entries(sites)) networks[key] = { ...networks[key], site };
  return networks;
}

// The networks of the nodes, read again every 30 s. Every node gets an entry once read, so a page tells "read,
// nothing reported" from "not read yet"; a node whose cluster or report cannot be read is unavailable, and a
// cluster whose Station API does not answer shows no link state.
export function useNodeNetworks(nodes: CRDNode[]) {
  const [networks, setNetworks] = useState<Record<string, NodeNetworkDisplay>>({});
  // The same nodes in another order or with other states keep what was read.
  const targetsKey = useMemo(
    () => JSON.stringify(nodes.map(({ metadata }) => [metadata.namespace ?? "", metadata.name]).sort()),
    [nodes],
  );
  useEffect(() => {
    const targets: [string, string][] = JSON.parse(targetsKey);
    const controller = new AbortController();
    let timer = 0;
    const refresh = async () => {
      const next = await readNetworks(targets, controller.signal);
      if (controller.signal.aborted) return;
      setNetworks(next);
      timer = window.setTimeout(refresh, 30000);
    };
    setNetworks({});
    void refresh();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [targetsKey]);
  return networks;
}
