type ByCluster<T> = Record<string, T[]>;

// Reads one list per cluster at once: the items of the clusters that answered, and why the others did not.
export async function readByCluster<T>(
  clusterIDs: string[],
  list: (clusterID: string) => Promise<{ items: T[] }>,
) {
  const results = await Promise.allSettled(clusterIDs.map((id) => list(id)));
  const read: ByCluster<T> = {};
  const failures: { clusterID: string; message: string }[] = [];
  results.forEach((result, index) => {
    const clusterID = clusterIDs[index];
    if (result.status === "fulfilled") read[clusterID] = result.value.items;
    else failures.push({ clusterID, message: (result.reason as Error).message });
  });
  return { read, failures };
}

// The lists of the clusters asked for: one that could not be read this time keeps what was read before.
export function keepUnread<T>(before: ByCluster<T>, clusterIDs: string[], read: ByCluster<T>): ByCluster<T> {
  const known = { ...before, ...read };
  return Object.fromEntries(clusterIDs.filter((id) => id in known).map((id) => [id, known[id]]));
}
