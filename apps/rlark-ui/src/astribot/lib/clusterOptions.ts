export type RegistryClusterOption = { id: string; name: string };

// Registry delivery names a cluster by its ID without the prefix rlark-, never by its display name.
export function registryClusterOption(cluster: {
  id: string;
  name?: string;
}): RegistryClusterOption {
  return {
    id: cluster.id.replace(/^rlark-/, ""),
    name: cluster.name || cluster.id,
  };
}
