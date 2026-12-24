// Rules on the record RLark keeps of a site node: which ones a list shows and which may be deleted.
import type { StationItem } from "../api.js";

// The site nodes a phase filter shows: every one that was not removed, or those of the phase asked for. A removed
// node's record is no node of the site: the list leaves it out unless it is asked for.
export function stationsOfPhase(
  items: StationItem[],
  phase: string,
): StationItem[] {
  if (phase === "Retired") return items.filter((item) => item.spec.retired);
  return items.filter(
    (item) =>
      !item.spec.retired && (!phase || item.status?.node?.state === phase),
  );
}

export function stationHasNodeUIDConflict(item: StationItem): boolean {
  return (
    item.status?.node?.state === "Conflict" &&
    item.status.node.conditions?.some(
      (condition) =>
        condition.type === "IdentityMatched" &&
        condition.status === "False" &&
        condition.reason === "NodeUIDChanged",
    ) === true
  );
}

// A record an administrator may delete: its node was removed, another Node reports under its name, or its node
// does not report and RLark has no Node of the name (hasNode).
export function stationDeletable(item: StationItem, hasNode: boolean): boolean {
  if (stationHasNodeUIDConflict(item)) return Boolean(item.metadata.uid);
  const state = item.status?.node?.state;
  return (
    item.spec.retired === true ||
    state === "Conflict" ||
    (!hasNode && state !== "Bound")
  );
}
