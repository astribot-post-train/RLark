export const DENSE_TOPOLOGY_NODE_THRESHOLD = 24;
export const DENSE_TOPOLOGY_PATH_THRESHOLD = 80;

export function shouldUseDenseGlobalTopology(
  nodeCount: number,
  pathCount: number,
): boolean {
  return (
    nodeCount > DENSE_TOPOLOGY_NODE_THRESHOLD ||
    pathCount > DENSE_TOPOLOGY_PATH_THRESHOLD
  );
}
