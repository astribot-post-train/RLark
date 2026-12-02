import { useEffect, useState } from "react";
import { machinesApi } from "../api";
import { machineLANAddresses } from "../lib/machineLAN";
import type { Machine } from "../lib/siteNodeDisplay";

// The robots' Machines by node name, read while the page shows robots that pass between their vendor and RLark. Only
// an administrator may read them: another sees who holds each robot now, from its Node.
export function useHolderMachines(enabled: boolean): Record<string, Machine> {
  return useRobotMachines(enabled).machines;
}

// Share Machines polling when a screen needs both holder controls and LAN addresses.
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
          // A machine that reads as before stays the same object: what shows it is not drawn again.
          (list) => {
            if (abort.signal.aborted) return;
            if (includeLAN) {
              const next = machineLANAddresses(list.items);
              setLAN((current) => {
                const keys = Object.keys(next);
                return keys.length === Object.keys(current).length &&
                  keys.every((key) => next[key] === current[key])
                  ? current
                  : next;
              });
            }
            setMachines((current) => {
              const next = Object.fromEntries(
                list.items
                  .filter((machine) => machine.node_name && machine.holder)
                  .map((machine) => {
                    const before = current[machine.node_name!];
                    return [
                      machine.node_name!,
                      before &&
                      JSON.stringify(before) === JSON.stringify(machine)
                        ? before
                        : machine,
                    ];
                  }),
              );
              const names = Object.keys(next);
              return names.length === Object.keys(current).length &&
                names.every((name) => next[name] === current[name])
                ? current
                : next;
            });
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
