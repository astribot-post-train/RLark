// The site network: its sites, what each one scans, its nodes, and what an administrator declares of it.
import { requestJson, withQuery } from "../api.js";
import type { Condition } from "./api.js";
import type { SiteNode } from "./lib/siteNodeDisplay.js";

export interface SiteNetworkMember {
  clusterID: string;
  nodeName: string;
  role: string;
  site: string;
  address: string;
}

export interface SiteNetworkNodeClass {
  name: string;
  hasAccess: boolean;
  hasDiscovery: boolean;
  entryPort?: number;
  hostKeyFingerprints?: string[];
}

export interface SiteNetworkDiscovery {
  enabled: boolean;
  ranges: string[];
  // The Gateway fills in its own when it is left out.
  intervalSeconds?: number;
  from: { clusterID: string; nodeName: string };
  includeUnclassified?: boolean;
  sshPorts?: number[];
}

export interface SiteNetworkSite {
  name: string;
  clusters: string[];
  discovery?: SiteNetworkDiscovery;
}

export interface SiteNetworkView {
  resourceVersion: string;
  generation: number;
  sites: SiteNetworkSite[];
  members: SiteNetworkMember[];
  nodeClasses: SiteNetworkNodeClass[];
  status: {
    observedGeneration?: number;
    members?: number;
    unreachable?: string[];
    conditions?: Condition[];
  };
}

export interface SiteNetworkDiscoveryInput {
  resourceVersion: string;
  discovery: SiteNetworkDiscovery | null;
}

export interface SiteDiscoveryScan {
  id: string;
  startedAt: string;
  phase: "Running" | "Succeeded" | "Failed" | "TimedOut";
  total: number;
  completed: number;
  failed: number;
}

const sitePath = (site: string) => `/api/v1/station/site-network/sites/${encodeURIComponent(site)}`;

// What an administrator declares of the site network; a node's other fields are kept as they are.
export interface SiteNetworkSpec {
  resourceVersion: string;
  nodes: { clusterID: string; nodeName: string; relay?: boolean; endpoints?: { address?: string; scope: string }[]; [field: string]: unknown }[];
}

export const siteNetworkApi = {
  spec() {
    return requestJson<SiteNetworkSpec>("/api/v1/station/site-network/spec");
  },
  updateSpec(spec: SiteNetworkSpec) {
    return requestJson<SiteNetworkSpec>("/api/v1/station/site-network/spec", { method: "PUT", body: { resourceVersion: spec.resourceVersion, nodes: spec.nodes } });
  },
  getScan(site: string, signal?: AbortSignal) {
    return requestJson<SiteDiscoveryScan | null>(`${sitePath(site)}/scan`, { signal });
  },
  startScan(site: string, id: string) {
    return requestJson<SiteDiscoveryScan>(`${sitePath(site)}/scan`, { method: "POST", body: { id } });
  },
  get(signal?: AbortSignal) {
    return requestJson<SiteNetworkView>("/api/v1/station/site-network", { signal });
  },
  updateDiscovery(site: string, input: SiteNetworkDiscoveryInput) {
    return requestJson<SiteNetworkView>(`${sitePath(site)}/discovery`, { method: "PUT", body: input });
  },
};

export const siteNodesApi = {
  list(clusterID: string, signal?: AbortSignal) {
    return requestJson<{ items: SiteNode[] }>(
      withQuery("/api/v1/site-nodes", { cluster_id: clusterID }),
      { signal },
    );
  },
};
