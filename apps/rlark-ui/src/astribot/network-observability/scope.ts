// The cluster and node the page is narrowed to, as its address carries them.
export interface NetworkObservabilityScope {
  cluster: string;
  node: string;
}

export function parseNetworkObservabilityScope(
  search = typeof window !== "undefined" ? window.location.search : "",
): NetworkObservabilityScope {
  const params = new URLSearchParams(search);
  return {
    cluster: (params.get("cluster") ?? "").trim(),
    node: (params.get("node") ?? "").trim(),
  };
}

export function buildNetworkObservabilityPath(
  scope: Partial<NetworkObservabilityScope>,
): string {
  const params = new URLSearchParams();
  if (scope.cluster) params.set("cluster", scope.cluster);
  if (scope.node) params.set("node", scope.node);
  const query = params.toString();
  return query
    ? `/admin/network-observability?${query}`
    : "/admin/network-observability";
}
