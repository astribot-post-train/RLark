// A JSON annotation a robot's agents write on its Node: the fallback while it is absent or not valid JSON, so a
// half-written or hand-edited record never breaks a page.
export function parseAnnotation<T>(raw: string | undefined, fallback: T): T {
  try {
    return raw ? (JSON.parse(raw) as T) : fallback;
  } catch {
    return fallback;
  }
}
