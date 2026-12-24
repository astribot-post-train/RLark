const PUBLIC_PREFIX = "/rlark";

export type WebBase = "" | typeof PUBLIC_PREFIX;

// What the server wrote into the page it served; the request code also runs in tests, which have no page.
const pageMeta = (name: string) =>
  globalThis.document?.querySelector<HTMLMetaElement>(`meta[name="${name}"]`)?.content;

export function webBase(): WebBase {
  return pageMeta("rlark-web-base") === PUBLIC_PREFIX ? PUBLIC_PREFIX : "";
}

// The public server marks the page it serves. The prefix does not tell: the internal server also serves the full
// console under /rlark/.
export function publicEdition(): boolean {
  return pageMeta("rlark-edition") === "public";
}

// Whether a path is a page or something below it, with or without a query or a fragment; every path is under "".
export function isUnder(path: string, page: string): boolean {
  return path.startsWith(page) && /^(?:[/?#]|$)/.test(path.slice(page.length));
}

// Prefix one browser path. A path that already carries the prefix is left alone so a redirect cannot stack it.
export function withWebBase(path: string, base: WebBase = webBase()): string {
  return path.startsWith("/") && !isUnder(path, base) ? base + path : path;
}

export function stripWebBase(path: string, base: WebBase = webBase()): string {
  if (!isUnder(path, base)) return path;
  const page = path.slice(base.length);
  return page.startsWith("/") ? page : `/${page}`;
}
