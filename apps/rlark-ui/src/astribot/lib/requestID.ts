// A new id for every request: whoever acts on it does each id once. A DNS label, so it also fits a Kubernetes label
// value.
export function newRequestID(prefix: string, now = Date.now(), random = Math.random): string {
  const stamp = Math.floor(now / 1000).toString(36);
  const suffix = Math.floor(random() * 0x1000000)
    .toString(36)
    .padStart(4, "0")
    .slice(-4);
  return `${prefix}-${stamp}-${suffix}`;
}
