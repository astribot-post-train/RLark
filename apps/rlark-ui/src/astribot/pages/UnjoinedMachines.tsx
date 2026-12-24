import { useState } from "react";
import type { Machine } from "../lib/machine.js";
import { stillJoinable } from "../lib/machineSelection";
import { JoinMachinesDialog } from "./JoinMachinesDialog";
import type { JoinMethod } from "./JoinMethodShared";
import { ClassDifferencesForm } from "./UnjoinedMachineSelection";
import { UnjoinedMachinesPanel } from "./UnjoinedMachinesPanel";
import { useTickedMachines, type SetTicked } from "./useTickedMachines";
import { useUnjoinedMachines } from "./useUnjoinedMachines";

// The machines being confirmed, as they were when chosen, and the labels typed for them; none while it is closed.
function useJoinDialog({
  clusterID,
  machines: { list, discovery, load },
  setTicked,
}: {
  clusterID: string;
  machines: ReturnType<typeof useUnjoinedMachines>;
  setTicked: SetTicked;
}) {
  const [machines, setMachines] = useState<Machine[]>([]);
  const [labels, setLabels] = useState<Record<string, string>>({});

  const canSubmitMachines = () => {
    const submittedAt = Date.now();
    return machines.every((machine) => {
      const current = list?.items.find(({ name }) => name === machine.name);
      return stillJoinable(machine, current, clusterID, discovery.scan?.id, submittedAt);
    });
  };
  const onJoined = async (joined: string[]) => {
    setTicked((cur) => cur.filter((name) => !joined.includes(name)));
    await load();
    // A refused machine stays in the dialog, to be corrected and submitted again.
    setMachines((cur) => cur.filter((machine) => !joined.includes(machine.name)));
  };

  return {
    machines,
    labels,
    canSubmitMachines,
    onJoined,
    open: (targets: Machine[], targetLabels: Record<string, string>) => {
      setMachines(targets);
      setLabels(targetLabels);
    },
    onClose: () => setMachines([]),
  };
}

type Props = {
  zh: boolean;
  clusterID: string;
  clusterName: string;
  site: string;
  scanDisabledReason?: string;
  ticked: string[];
  setTicked: SetTicked;
  onViewProgress: () => void;
  onUseMethod: (method: JoinMethod) => void;
  onOpenSSHJoin: (record: string) => void;
};

export function UnjoinedMachines({
  zh,
  clusterID,
  clusterName,
  site,
  scanDisabledReason,
  ticked,
  setTicked,
  onViewProgress,
  onUseMethod,
  onOpenSSHJoin,
}: Props) {
  const machines = useUnjoinedMachines({ clusterID, site, zh });
  const { list, error } = machines;
  const selection = useTickedMachines({ clusterID, machines, ticked, setTicked });
  const { open: openDialog, ...dialog } = useJoinDialog({ clusterID, machines, setTicked });

  return (
    <>
      <UnjoinedMachinesPanel
        zh={zh}
        clusterID={clusterID}
        site={site}
        scanDisabledReason={scanDisabledReason}
        machines={machines}
        selection={selection}
        onJoin={(targets) => openDialog(targets, selection.labelsFor(targets))}
        onViewProgress={onViewProgress}
        onUseMethod={onUseMethod}
        onOpenSSHJoin={onOpenSSHJoin}
      />
      {Object.keys(selection.labelChoices).length > 0 && (
        <ClassDifferencesForm
          zh={zh}
          choices={selection.labelChoices}
          labels={selection.labels}
          onChange={selection.setLabel}
        />
      )}
      {error && (
        <div className="cert-error" role="alert">
          {error}
        </div>
      )}
      {dialog.machines.length > 0 && (
        <JoinMachinesDialog
          {...dialog}
          zh={zh}
          clusterID={clusterID}
          clusterName={clusterName}
          classes={list?.classes ?? {}}
          onUseCode={() => {
            dialog.onClose();
            onUseMethod("code");
          }}
        />
      )}
    </>
  );
}
