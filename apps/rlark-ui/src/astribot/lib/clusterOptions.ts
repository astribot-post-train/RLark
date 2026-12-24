export type RegistryClusterOption = { id: string; name: string };

// Registry delivery names a cluster by its ID without the prefix rlark-, never by its display name.
export const registryClusterOption = ({ id, name }: RegistryClusterOption): RegistryClusterOption =>
  ({ id: id.replace(/^rlark-/, ""), name });
