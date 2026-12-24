// A JSON record of a robot's Node annotation or of the tab's storage: the fallback while it is absent or not valid JSON,
// so a half-written or hand-edited one never breaks a page.
export function parseJSON<T>(raw: string | null | undefined, fallback: T): T {
  try {
    return raw ? (JSON.parse(raw) as T) : fallback;
  } catch {
    return fallback;
  }
}
