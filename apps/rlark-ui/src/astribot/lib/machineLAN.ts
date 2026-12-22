import type { Machine } from "./machine";

// Scope a discovered node name by its cluster identity.
export function machineLANKey(clusterID: string, nodeName: string): string {
  return JSON.stringify([clusterID, nodeName]);
}

// Discovery can verify a linked robot before its Machine join status catches up.
function isLinked(machine: Machine): boolean {
  if (machine.identity_verified === "False") return false;
  return machine.phase === "Joined" || (machine.phase === "Admitted" && machine.identity_verified === "True");
}

// Select the latest unambiguous LAN observation for each associated node.
export function machineLANAddresses(
  machines: readonly Machine[],
): Record<string, string> {
  const latest = new Map<string, { seen: number; address: string }>();
  for (const machine of machines) {
    const { cluster_id, node_name, address } = machine;
    const seen = Date.parse(machine.last_seen ?? "");
    if (!isLinked(machine) || !cluster_id || !node_name || !address || Number.isNaN(seen)) continue;
    const key = machineLANKey(cluster_id, node_name);
    const previous = latest.get(key);
    if (!previous || seen > previous.seen) {
      latest.set(key, { seen, address });
    } else if (seen === previous.seen && previous.address !== address) {
      // Two addresses from the same observation cannot be ordered reliably.
      latest.set(key, { seen, address: "" });
    }
  }
  return Object.fromEntries(
    [...latest].filter(([, { address }]) => address).map(([key, { address }]) => [key, address]),
  );
}
