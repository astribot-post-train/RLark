import { useEffect, useState } from "react";
import { machinesApi } from "../joiningApi";
import { machineLANAddresses } from "../lib/machineLAN";
import type { Machine } from "../lib/machine";

// The current map when next has the same keys and values, so React keeps it and draws nothing again.
function sameEntries<T>(current: Record<string, T>, next: Record<string, T>): Record<string, T> {
  const keys = Object.keys(next);
  return keys.length === Object.keys(current).length && keys.every((key) => next[key] === current[key])
    ? current
    : next;
}

// The robots' Machines by node name. One that reads as before stays the same object: what shows it is not drawn again.
function robotMachines(current: Record<string, Machine>, items: Machine[]): Record<string, Machine> {
  const next: Record<string, Machine> = {};
  for (const machine of items) {
    if (!machine.node_name || !machine.holder) continue;
    const before = current[machine.node_name];
    next[machine.node_name] = JSON.stringify(before) === JSON.stringify(machine) ? before : machine;
  }
  return sameEntries(current, next);
}

// The robots' Machines by node name (and their LAN addresses when asked), read while the page shows robots that pass
// between their vendor and RLark. Only an administrator may read them: another sees who holds each robot now, from its Node.
export function useRobotMachines(enabled: boolean, includeLAN = false) {
  const [machines, setMachines] = useState<Record<string, Machine>>({});
  const [lan, setLAN] = useState<Record<string, string>>({});
  useEffect(() => {
    if (!enabled) return;
    const abort = new AbortController();
    let reading = false;
    const read = async () => {
      if (reading) return;
      reading = true;
      // A failed read keeps what the last one said.
      const list = await machinesApi.list("", abort.signal).catch(() => undefined);
      reading = false;
      if (!list || abort.signal.aborted) return;
      if (includeLAN) setLAN((current) => sameEntries(current, machineLANAddresses(list.items)));
      setMachines((current) => robotMachines(current, list.items));
    };
    void read();
    const timer = window.setInterval(() => void read(), 5000);
    return () => {
      abort.abort();
      window.clearInterval(timer);
    };
  }, [enabled, includeLAN]);
  return { machines, lan };
}
