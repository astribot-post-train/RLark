/** The elements of one map that another part of it moves the focus to or names. */
export const stationMapIDs = (id: string) => ({
  grid: `${id}-grid`,
  link: (linkID: string) => `${id}-link-${linkID}`,
  site: (site: string) => `${id}-site-${site}`,
  linkStats: `${id}-link-stats`,
  distribution: `${id}-node-distribution`,
  siteNetwork: `${id}-site-network`,
});
export type StationMapIDs = ReturnType<typeof stationMapIDs>;
