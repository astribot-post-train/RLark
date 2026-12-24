import { useEffect, useState } from "react";
import type { Machine } from "../lib/machine.js";
import { canJoinCluster, labelOverrides } from "../lib/machineSelection";
import { machineLabelChoices } from "../lib/nodeClass";
import type { useUnjoinedMachines } from "./useUnjoinedMachines";

export type SetTicked = (update: string[] | ((current: string[]) => string[])) => void;

// The ticked machines of the scan that can join, and the label form about them.
export function useTickedMachines({
  clusterID,
  machines: { list, scanned },
  ticked,
  setTicked,
}: {
  clusterID: string;
  machines: ReturnType<typeof useUnjoinedMachines>;
  ticked: string[];
  setTicked: SetTicked;
}) {
  const [labels, setLabels] = useState<Record<string, string>>({});
  // The typed labels are the ticked machines': they go with the last tick, so the next batch starts from its class's.
  useEffect(() => {
    if (!ticked.length) setLabels({});
  }, [ticked]);
  const chosen = scanned.filter(
    (machine) => canJoinCluster(machine, clusterID) && ticked.includes(machine.name),
  );
  const labelChoices = machineLabelChoices(chosen, list?.classes ?? {});
  return {
    ticked,
    setTicked,
    chosen,
    labels,
    labelChoices,
    setLabel: (key: string, value: string) => setLabels((cur) => ({ ...cur, [key]: value })),
    toggle: (name: string) =>
      setTicked((cur) =>
        cur.includes(name) ? cur.filter((item) => item !== name) : [...cur, name],
      ),
    // The label form is about the ticked machines: a row's own Join of another machine takes none of it.
    labelsFor: (targets: Machine[]) =>
      targets.every((machine) => ticked.includes(machine.name))
        ? labelOverrides(labels, labelChoices)
        : {},
  };
}
