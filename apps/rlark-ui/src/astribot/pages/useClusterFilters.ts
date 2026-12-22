import { useEffect, useState } from "react";
import { ourClusterTypeLabel, type ClusterSummary } from "../lib/clusterDisplay";

const chosenOrAll = (chosen: string[], value: string) =>
  chosen.length === 0 || chosen.includes(value);

// The search, the type and phase filters and the page of the cluster list.
export function useClusterFilters(clusters: ClusterSummary[], zh: boolean) {
  const [query, setQuery] = useState("");
  const [phases, setPhases] = useState<string[]>([]);
  const [types, setTypes] = useState<string[]>([]);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  useEffect(() => setPage(1), [pageSize, phases, types, query]);

  const wanted = query.trim().toLowerCase();
  const filtered = clusters.filter((cluster) => {
    const { name, id, type, clusterType, region, location } = cluster;
    const searchable = `${name} ${id} ${type} ${ourClusterTypeLabel(clusterType, zh)} ${region} ${location}`;
    return (
      searchable.toLowerCase().includes(wanted) &&
      chosenOrAll(phases, cluster.phase) &&
      chosenOrAll(types, clusterType ?? "none")
    );
  });

  // The list can shrink under the page being read.
  const currentPage = Math.min(page, Math.max(1, Math.ceil(filtered.length / pageSize)));
  return {
    query,
    setQuery,
    phases,
    setPhases,
    types,
    setTypes,
    total: filtered.length,
    shown: filtered.slice((currentPage - 1) * pageSize, currentPage * pageSize),
    page: currentPage,
    setPage,
    pageSize,
    setPageSize,
  };
}
