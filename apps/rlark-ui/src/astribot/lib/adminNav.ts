import type { AdminNavItem } from "../../types";

// The page an entry of the admin navigation opens, as navigate takes it: an entry of its own, or a sub-page.
export const navTarget = (item: AdminNavItem): [page: string, sub?: string] =>
  item.subPageOf ? [item.subPageOf, item.id] : [item.id];

export function isCurrentPage(item: AdminNavItem, page: string, sub: string) {
  const [itemPage, itemSub] = navTarget(item);
  return page === itemPage && (itemSub === undefined || sub === itemSub);
}
