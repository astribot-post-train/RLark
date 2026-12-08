// RLARK_WEB_BASE is the console's browser prefix. Empty and "/" keep the
// internal entry at the host root. The public entry is the one other value,
// "/rlark", baked in by Vite as BASE_URL (see vite.config.ts).

const PUBLIC_PREFIX = "/rlark";

export function normalizeWebBase(
  value: string | undefined | null,
): "" | "/rlark" {
  const raw = (value ?? "").trim();
  if (raw === "" || raw === "/") return "";
  const bare = raw.endsWith("/") ? raw.slice(0, -1) : raw;
  if (bare === PUBLIC_PREFIX) return PUBLIC_PREFIX;
  throw new Error("RLARK_WEB_BASE must be empty or /rlark");
}

export function webBase(): "" | "/rlark" {
  // Node (the tests) has no import.meta.env. Vite inlines BASE_URL.
  if (import.meta.env === undefined) return "";
  return normalizeWebBase(import.meta.env.BASE_URL);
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
