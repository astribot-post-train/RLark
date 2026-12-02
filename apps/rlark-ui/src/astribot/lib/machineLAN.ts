import type { Machine } from "./siteNodeDisplay";

// Scope a discovered node name by its cluster identity.
export function machineLANKey(clusterID: string, nodeName: string): string {
  return JSON.stringify([clusterID, nodeName]);
}

// Select the latest unambiguous LAN observation for each associated node.
export function machineLANAddresses(
  machines: readonly Machine[],
): Record<string, string> {
  const latest = new Map<string, { seen: number; address: string }>();
  for (const machine of machines) {
    // Discovery can verify a linked robot before its Machine join status catches up.
    const linked =
      machine.phase === "Joined" ||
      (machine.phase === "Admitted" && machine.identity_verified === "True");
    if (
      !linked ||
      machine.identity_verified === "False" ||
      !machine.cluster_id ||
      !machine.node_name ||
      !machine.address ||
      !machine.last_seen
    )
      continue;
    const seen = Date.parse(machine.last_seen);
    if (!Number.isFinite(seen)) continue;
    const key = machineLANKey(machine.cluster_id, machine.node_name);
    const previous = latest.get(key);
    if (!previous || seen > previous.seen) {
      latest.set(key, { seen, address: machine.address });
    } else if (seen === previous.seen && previous.address !== machine.address) {
      // Two addresses from the same observation cannot be ordered reliably.
      latest.set(key, { seen, address: "" });
    }
  }
  return Object.fromEntries(
    Array.from(latest)
      .filter(([, value]) => value.address)
      .map(([key, value]) => [key, value.address]),
  );
}
