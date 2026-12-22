import type { RegistryTagDetailPage } from "../registryApi.js";
import { groupRegistryVersions, splitRepository, type RegistryVersion } from "./registryVersions.js";

/** The first page of a repository's tags, or why it could not be read. */
export type RepositoryPreview = { page: RegistryTagDetailPage } | { error: unknown };

export type RepositorySort = "time" | "name";

export interface RepositoryRow {
  name: string;
  namespace: string;
  short: string;
  preview?: RepositoryPreview;
  versions?: RegistryVersion[];
  latest?: RegistryVersion;
}

function repositoryRow(name: string, preview: RepositoryPreview | undefined): RepositoryRow {
  const row = { name, ...splitRepository(name), preview };
  if (!preview || "error" in preview) return row;
  const versions = groupRegistryVersions(preview.page.items);
  // The registry pages tags by name, so the first of several pages need not hold the newest one.
  const latest = preview.page.next ? undefined : versions.find((version) => !version.unavailable);
  return { ...row, versions, latest };
}

function matchesTerm(row: RepositoryRow, term: string): boolean {
  const tags = row.versions?.flatMap((version) => version.tags) ?? [];
  return [row.name, ...tags].some((text) => text.toLowerCase().includes(term));
}

const latestBuild = (row: RepositoryRow) =>
  row.latest?.created ? Date.parse(row.latest.created) : -Infinity;

/** The repositories of one page that match the search and namespace (null for all), in the chosen order. */
export function repositoryRows(
  names: string[],
  previews: Record<string, RepositoryPreview>,
  { query, namespace, sort }: { query: string; namespace: string | null; sort: RepositorySort },
): RepositoryRow[] {
  const term = query.trim().toLowerCase();
  return names
    .map((name) => repositoryRow(name, previews[name]))
    .filter((row) => (namespace === null || row.namespace === namespace) && matchesTerm(row, term))
    .sort((a, b) => {
      const byName = a.name.localeCompare(b.name);
      return sort === "name" ? byName : latestBuild(b) - latestBuild(a) || byName;
    });
}

/** Each namespace of the page with how many repositories it has, by name. */
export function namespaceCounts(names: string[]): [namespace: string, count: number][] {
  const counts = new Map<string, number>();
  for (const name of names) {
    const { namespace } = splitRepository(name);
    counts.set(namespace, (counts.get(namespace) ?? 0) + 1);
  }
  return [...counts].sort(([a], [b]) => a.localeCompare(b));
}
