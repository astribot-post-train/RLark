// A version 4 UUID. The console may be served over plain HTTP, where crypto.randomUUID is unavailable.
export function randomUUID(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6] & 15) | 64;
  bytes[8] = (bytes[8] & 63) | 128;
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join("-");
}

// A new id for every request, shown on a robot's card and kept as a label value, so a short DNS label: whoever acts on
// it does each id once.
export const newRequestID = (prefix: string) => `${prefix}-${randomUUID().slice(0, 13)}`;
