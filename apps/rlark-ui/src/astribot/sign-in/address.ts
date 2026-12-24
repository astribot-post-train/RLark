import { withWebBase } from "../lib/webBase.js";

export type SignInBase = "" | "/rlark";

// Whether a path is a page or something below it, with or without a query or a fragment.
function isUnder(path: string, page: string): boolean {
  return path.startsWith(page) && /^(?:[/?#]|$)/.test(path.slice(page.length));
}

// The page is served at / and, behind the public prefix, under /rlark/: every path it reads or sends stays under the
// prefix it was served at.
export function servedBase(pathname: string): SignInBase {
  return isUnder(pathname, "/rlark") ? "/rlark" : "";
}

// The next parameter, always the last of the query. A redirect carries the address as the browser wrote it (nginx:
// next=$request_uri; the console: encodeURIComponent).
function nextParameter(search: string): string {
  const value = /^\?(?:.*?&)??next=(.*)$/.exec(search)?.[1] ?? "";
  if (!/^%2f/i.test(value)) return value;
  try {
    return decodeURIComponent(value);
  } catch {
    return "";
  }
}

function isOwnPath(value: string): boolean {
  // eslint-disable-next-line no-control-regex
  return /^\/(?![/\\])/.test(value) && !/[\x00-\x1f\x7f]/.test(value);
}

// Where to return to after signing in: the address asked for, if it is a path of this origin.
export function readNext(
  location: Pick<Location, "search" | "href">,
  base: SignInBase,
): string {
  const home = withWebBase("/", base);
  const next = nextParameter(location.search);
  if (!isOwnPath(next)) return home;
  if (!base || !isUnder(next, "/fleet")) return withWebBase(next, base);
  // Fleet is beside the prefix: the browser resolves its dots here, so that they cannot lead anywhere else.
  const target = new URL(next, location.href);
  return isUnder(target.pathname, "/fleet")
    ? target.pathname + target.search + target.hash
    : home;
}

// The page an account lands on: the one it asked for if its role has it, otherwise its own home.
export function landingPath(next: string, role: string, base: SignInBase): string {
  if (base && isUnder(next, "/fleet")) return next;
  if (role === "robot-operator") return withWebBase("/admin/stations", base);
  const path = isUnder(next, base) ? next.slice(base.length) : next;
  const page = path.startsWith("/") ? path : `/${path}`;
  const isEntrance = /^\/(?:overview\/?)?(?:[?#]|$)/.test(page);
  if (role === "admin") return withWebBase(isEntrance ? "/admin" : page, base);
  const isRefused =
    isUnder(page, "/admin") || (role === "viewer" && isUnder(page, "/terminal"));
  return withWebBase(isRefused ? "/" : page, base);
}
