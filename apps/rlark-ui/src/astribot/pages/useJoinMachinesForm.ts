import { useState } from "react";
import { robotModelsApi, type RobotModelItem } from "../joiningApi";
import { useAbortableRead } from "../components/useAbortableRead";
import type { Machine } from "../lib/machine";
import { joinCredentialGroups, type JoinCredentialInput } from "../lib/joinMachinesInput";
import { nodeClassModel, type NodeClasses } from "../lib/nodeClass";

export type MachineKindChoice = "Robot" | "Server" | "Unknown";
export type ServerForm = { user: string; password: string; sudo: string; nodeName: string };

function initialMachineType(machines: Machine[]): MachineKindChoice {
  if (machines.every((machine) => machine.machine_type === "Robot")) return "Robot";
  return machines.length === 1 && machines[0].machine_type === "Server" ? "Server" : "Unknown";
}

// What the join dialog asks for, with what follows from it and from the machines selected.
export function useJoinMachinesForm(machines: Machine[], classes: NodeClasses) {
  const [machineType, setMachineType] = useState(() => initialMachineType(machines));
  const [pickedClass, setPickedClass] = useState("");
  const [customModel, setCustomModel] = useState("");
  const [numbers, setNumbers] = useState<Record<string, string>>({});
  const [credentials, setCredentials] = useState<Record<string, JoinCredentialInput>>({});
  const [server, setServer] = useState<ServerForm>({ user: "", password: "", sudo: "", nodeName: "" });
  const [models, setModels] = useState<RobotModelItem[]>();
  const { error: modelsError } = useAbortableRead(async (signal) => {
    const { items } = await robotModelsApi.list(signal);
    if (!signal.aborted) setModels(items);
  }, []);

  const selectedMachine = machines.length === 1 ? machines[0] : undefined;
  const nodeClass = pickedClass || selectedMachine?.node_class || "";
  const model = nodeClassModel(classes[nodeClass]) || selectedMachine?.machine_model || "";
  const observedModel = selectedMachine?.observed_identity?.model;
  return {
    machineType,
    setMachineType,
    selectedMachine,
    // A machine no class recognises joins under the selected one.
    unclassified: machines.some((machine) => !machine.node_class),
    groups: joinCredentialGroups(
      machines
        .map((machine) => ({ ...machine, node_class: machine.node_class || nodeClass }))
        .filter((machine) => machine.node_class),
      classes,
    ),
    nodeClass,
    setPickedClass,
    model,
    customModel,
    setCustomModel,
    selectedRobotModel: model || customModel,
    observedModel,
    observedModelUnknown:
      Boolean(observedModel) && models?.some((item) => item.name === observedModel) === false,
    models: models ?? [],
    modelsError,
    numbers,
    setNumber: (name: string, value: string) => setNumbers((current) => ({ ...current, [name]: value })),
    credentials,
    setCredential: (name: string, patch: Partial<JoinCredentialInput>) =>
      setCredentials((current) => ({
        ...current,
        [name]: { ...(current[name] ?? { password: "", sudo: "" }), ...patch },
      })),
    server,
    setServer,
  };
}

export type JoinMachinesForm = ReturnType<typeof useJoinMachinesForm>;
