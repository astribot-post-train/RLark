const PUBLIC_PREFIX = "/rlark";

export function webBase(): "" | "/rlark" {
  const base = globalThis.document?.querySelector<HTMLMetaElement>(
    'meta[name="rlark-web-base"]',
  )?.content;
  return base === PUBLIC_PREFIX ? PUBLIC_PREFIX : "";
}

// The public server marks the page it serves. The prefix does not tell: the internal server also serves the full
// console under /rlark/.
export function publicEdition(): boolean {
  return globalThis.document?.querySelector<HTMLMetaElement>('meta[name="rlark-edition"]')?.content === "public";
}

// Prefix one browser path. Query and hash stay attached. A path that already
// carries the prefix is left alone so a redirect cannot stack it.
export function withWebBase(
  path: string,
  base: "" | "/rlark" = webBase(),
): string {
  if (!base || !path.startsWith("/")) return path;
  const cut = path.search(/[?#]/);
  const pathname = cut === -1 ? path : path.slice(0, cut);
  const suffix = cut === -1 ? "" : path.slice(cut);
  if (pathname === base || pathname.startsWith(`${base}/`)) return path;
  if (pathname === "/") return `${base}/${suffix}`;
  return `${base}${pathname}${suffix}`;
}

export function stripWebBase(
  pathname: string,
  base: "" | "/rlark" = webBase(),
): string {
  if (!base) return pathname;
  if (pathname === base) return "/";
  if (pathname.startsWith(`${base}/`))
    return pathname.slice(base.length) || "/";
  return pathname;
}
