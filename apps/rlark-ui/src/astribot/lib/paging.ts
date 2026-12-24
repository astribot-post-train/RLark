// The page asked for, counted from 1, or the last one when the list has become shorter.
export function pageOf<T>(items: T[], pageSize: number, wantedPage: number) {
  const pages = Math.max(1, Math.ceil(items.length / pageSize));
  const page = Math.min(wantedPage, pages);
  return { pages, page, items: items.slice((page - 1) * pageSize, page * pageSize) };
}
