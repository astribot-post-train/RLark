// The addresses of a WHEP session: where it is asked for, and which of the answers may be renewed and deleted.

export type ResolvedWhepSession =
  | { ok: true; url: string }
  | {
      ok: false;
      reason: "missing" | "namespace" | "cross-origin" | "resource";
    };

// The resource is the stream path with only its final `/stream` segment rewritten.
// An earlier "stream" (a node name, for example) stays put, and the query keeps
// the namespace alone so fps and any other stream parameter are not forwarded.
export function cameraWhepPath(streamPath: string): string {
  const base = new URL(streamPath, "https://whep.invalid");
  const segments = base.pathname.split("/");
  if (segments[segments.length - 1] === "stream")
    segments[segments.length - 1] = "whep";
  const namespace = base.searchParams.get("namespace");
  const query = new URLSearchParams();
  if (namespace) query.set("namespace", namespace);
  const search = query.toString();
  return `${segments.join("/")}${search ? `?${search}` : ""}`;
}

// Gateway sessions are uuid.NewString(): 8-4-4-4-12 hex. Anything else is not a
// session id, so it must not become a PUT or DELETE target.
const WHEP_SESSION_UUID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

// Location is accepted only when it is this POST pathname plus /<uuid> on this origin, with exactly the camera's
// namespace as its query. A foreign origin or userinfo must not receive the IAM Authorization header, cookies, or a
// session PUT/DELETE; the caller treats any refusal as a technical failure.
export function resolveWhepSession(
  location: string | null,
  namespace: string,
  origin: string,
  postPath: string,
): ResolvedWhepSession {
  if (!location?.trim()) return { ok: false, reason: "missing" };
  const page = new URL(origin);
  const resolved = new URL(location, page);
  if (resolved.origin !== page.origin || resolved.username || resolved.password)
    return { ok: false, reason: "cross-origin" };
  const names = resolved.searchParams.getAll("namespace");
  const extraQuery = [...resolved.searchParams.keys()].some((key) => key !== "namespace");
  if (extraQuery || names.length !== 1 || names[0] !== namespace) return { ok: false, reason: "namespace" };
  const prefix = `${new URL(postPath, page).pathname.replace(/\/+$/, "")}/`;
  const session = resolved.pathname.slice(prefix.length);
  if (resolved.hash || !resolved.pathname.startsWith(prefix) || !WHEP_SESSION_UUID.test(session))
    return { ok: false, reason: "resource" };
  return { ok: true, url: `${resolved.origin}${resolved.pathname}${resolved.search}` };
}
