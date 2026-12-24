import { stationsApi, type StationItem, type StationListQuery } from "../api.js";

export class RepeatedCursorError extends Error {}

// Every station of the query, over all pages. A page cursor that comes back would never end the read.
export async function listAllStations(query: Omit<StationListQuery, "limit" | "continue">, signal: AbortSignal) {
  const items: StationItem[] = [];
  const cursors = new Set<string>();
  let next: string | undefined;
  do {
    const page = await stationsApi.list({ ...query, limit: "200", continue: next }, signal);
    items.push(...page.items);
    next = page.continue;
    if (next && cursors.has(next)) throw new RepeatedCursorError("Repeated station page cursor");
    if (next) cursors.add(next);
  } while (next);
  return items;
}
