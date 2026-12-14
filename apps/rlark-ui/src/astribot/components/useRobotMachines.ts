import { useEffect, useState } from "react";
import { machinesApi } from "../api";
import { machineLANAddresses } from "../lib/machineLAN";
import type { Machine } from "../lib/machine";

// The current map when next has the same keys and values, so React keeps it and draws nothing again.
function sameEntries<T>(current: Record<string, T>, next: Record<string, T>): Record<string, T> {
  const keys = Object.keys(next);
  return keys.length === Object.keys(current).length && keys.every((key) => next[key] === current[key]) ? current : next;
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
    const read = () => {
      if (reading || abort.signal.aborted) return;
      reading = true;
      void machinesApi
        .list("", abort.signal)
        .then(
          (list) => {
            if (abort.signal.aborted) return;
            if (includeLAN) setLAN((current) => sameEntries(current, machineLANAddresses(list.items)));
            // A machine that reads as before stays the same object: what shows it is not drawn again.
            setMachines((current) => sameEntries(current, Object.fromEntries(
              list.items
                .filter((machine) => machine.node_name && machine.holder)
                .map((machine) => {
                  const before = current[machine.node_name!];
                  return [machine.node_name!, before && JSON.stringify(before) === JSON.stringify(machine) ? before : machine];
                }),
            )));
          },
          () => undefined,
        )
        .finally(() => {
          reading = false;
        });
    };
    void read();
    const timer = window.setInterval(read, 5000);
    return () => {
      abort.abort();
      window.clearInterval(timer);
    };
  }, [enabled, includeLAN]);
  return { machines, lan };
}
