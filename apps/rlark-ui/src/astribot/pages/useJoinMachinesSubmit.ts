import { useEffect, useState, type Dispatch, type SetStateAction } from "react";
import { machinesApi, nodeJoinsApi } from "../api";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import type { AdmittedMachine, Machine } from "../lib/machine";
import {
  joinCredentialProblem,
  joinNumberProblem,
  type JoinCredentialGroup,
  type JoinCredentialInput,
} from "../lib/machineJoin";
import { sshJoinFailure, sshJoinFailureReason } from "../lib/joinForm";
import type { MachineKindChoice, ServerForm } from "./useJoinMachinesForm";

export interface JoinValidationInput {
  canSubmitMachines: boolean;
  machineType: MachineKindChoice;
  machines: Machine[];
  selectedMachine?: Machine;
  server: ServerForm;
  unclassified: boolean;
  nodeClass: string;
  selectedRobotModel: string;
  numbers: Record<string, string>;
  groups: JoinCredentialGroup[];
  credentials: Record<string, JoinCredentialInput>;
  zh: boolean;
}

type MachineWithHostKey = Machine & { host_key: string; host_key_algorithm: string };

const hasHostKey = (machine: Machine | undefined): machine is MachineWithHostKey =>
  Boolean(machine?.host_key && machine.host_key_algorithm);

// Why the join cannot be sent; without a problem, server is the one to log in to when it is a server's.
type JoinCheck = { problem?: string; server?: MachineWithHostKey };

function checkServerJoin({ selectedMachine, server, zh }: JoinValidationInput): JoinCheck {
  if (server.user.trim() && server.password && hasHostKey(selectedMachine)) {
    return { server: selectedMachine };
  }
  return {
    problem: bilingual(zh)(
      "单独选择一台带有已扫描 SSH 主机密钥的机器，并填写账号和口令。",
      "Select one machine with a scanned SSH host key and enter its account and password.",
    ),
  };
}

function robotJoinProblem({
  machines,
  unclassified,
  nodeClass,
  selectedRobotModel,
  numbers,
  groups,
  credentials,
  zh,
}: JoinValidationInput): string {
  const t = bilingual(zh);
  if ((unclassified || machines.length === 1) && (!nodeClass || !selectedRobotModel)) {
    return t("请选择机器人配置和型号。", "Select a robot class profile and model.");
  }
  if (unclassified && machines.some((m) => m.node_class && m.node_class !== nodeClass)) {
    return t(
      "所选机器里有别的机型，请分开加入。",
      "Some selected machines are of another class. Join them separately.",
    );
  }
  const found = joinNumberProblem(numbers, zh) || joinCredentialProblem(groups, credentials, zh);
  if (found) return found;
  if (machines.some((machine) => machine.machine_type === "Server")) {
    return t(
      "请按类型筛选后单独加入机器人或服务器。",
      "Filter by type and submit Robot and Server candidates separately.",
    );
  }
  return "";
}

export function validateJoinSubmit(input: JoinValidationInput): JoinCheck {
  const t = bilingual(input.zh);
  if (!input.canSubmitMachines) {
    return {
      problem: t(
        "所选机器的发现记录已过期或已不可加入。请返回列表重新选择。",
        "A selected machine is no longer recently seen or joinable. Return to the list and select again.",
      ),
    };
  }
  if (input.machineType === "Unknown") {
    return { problem: t("请选择机器人或普通服务器。", "Choose Robot or Server.") };
  }
  return input.machineType === "Server" ? checkServerJoin(input) : { problem: robotJoinProblem(input) };
}

const relayFailures = ["Unreachable", "RelayUnavailable", "RelayRejected"];

// A new password is written to the class, for this join and the later ones of the class.
async function saveClassPasswords({
  groups,
  credentials,
}: Pick<JoinValidationInput, "groups" | "credentials">) {
  for (const group of groups) {
    const typed = credentials[group.name];
    if (!typed?.password.trim()) continue;
    await machinesApi.setClassAccess(group.name, {
      node_password: typed.password,
      ...(typed.sudo.trim() ? { sudo_password: typed.sudo } : {}),
    });
  }
}

const serverJoinRequest = (
  clusterID: string,
  selectedMachine: MachineWithHostKey,
  server: ServerForm,
) => ({
  cluster_id: clusterID,
  machine_name: selectedMachine.name,
  machine_type: "Server" as const,
  ...(selectedMachine.machine_model ? { machine_model: selectedMachine.machine_model } : {}),
  address: selectedMachine.address ?? "",
  port: selectedMachine.port ?? 22,
  host_key: selectedMachine.host_key,
  host_key_algorithm: selectedMachine.host_key_algorithm,
  user: server.user.trim(),
  password: server.password,
  ...(server.sudo ? { sudo_password: server.sudo } : {}),
  ...(server.nodeName.trim() ? { node_name: server.nodeName.trim() } : {}),
});

type JoinSubmitInput = Omit<JoinValidationInput, "canSubmitMachines"> & {
  clusterID: string;
  labels: Record<string, string>;
  setServer: Dispatch<SetStateAction<ServerForm>>;
  // Asked at the moment of the press.
  canSubmitMachines: () => boolean;
  onJoined: (joined: string[]) => Promise<unknown>;
  onClose: () => void;
};

const robotAdmitRequest = ({
  clusterID,
  machines,
  labels,
  nodeClass,
  selectedRobotModel,
  numbers,
}: JoinSubmitInput) => ({
  cluster_id: clusterID,
  machines: machines.map(({ name }) => ({
    name,
    ...(numbers[name]?.trim() ? { number: Number(numbers[name]) } : {}),
  })),
  machine_type: "Robot" as const,
  ...(nodeClass ? { node_class: nodeClass } : {}),
  ...(selectedRobotModel ? { machine_model: selectedRobotModel } : {}),
  ...(Object.keys(labels).length ? { labels } : {}),
});

// A server's login that takes long is being tried through a relay: the dialog says so after ten seconds.
function useRelayRetrying(serverPending: boolean) {
  const [relayRetrying, setRelayRetrying] = useState(false);
  useEffect(() => {
    setRelayRetrying(false);
    if (!serverPending) return;
    const timer = window.setTimeout(() => setRelayRetrying(true), 10000);
    return () => window.clearTimeout(timer);
  }, [serverPending]);
  return relayRetrying;
}

export function useJoinMachinesSubmit(input: JoinSubmitInput) {
  const { zh, clusterID, machineType, onJoined, onClose } = input;
  const [answers, setAnswers] = useState<AdmittedMachine[]>([]);
  const [problem, setProblem] = useState("");
  const [offerCode, setOfferCode] = useState(false);
  const { pending, error: actionError, setError, run } = useAction();
  const relayRetrying = useRelayRetrying(pending && machineType === "Server");

  const submitServerJoin = async (machine: MachineWithHostKey) => {
    try {
      await nodeJoinsApi.create(serverJoinRequest(clusterID, machine, input.server));
      await onJoined([machine.name]);
      onClose();
    } catch (reason) {
      const reasonName = sshJoinFailureReason(reason);
      if (reasonName && relayFailures.includes(reasonName)) setOfferCode(true);
      throw new Error(sshJoinFailure(reasonName, (reason as Error).message, zh));
    } finally {
      input.setServer((current) => ({ ...current, password: "", sudo: "" }));
    }
  };

  const submitRobotJoin = async () => {
    await saveClassPasswords(input);
    const result = await machinesApi.admit(robotAdmitRequest(input));
    setAnswers(result.machines);
    await onJoined(result.machines.filter((answer) => answer.admitted).map((answer) => answer.name));
    if (result.machines.every((answer) => answer.admitted)) onClose();
  };

  const submit = () => {
    const { problem: validationError, server } = validateJoinSubmit({
      ...input,
      canSubmitMachines: input.canSubmitMachines(),
    });
    if (validationError) {
      setProblem(validationError);
      return;
    }
    setProblem("");
    setAnswers([]);
    setOfferCode(false);
    void run(() => (server ? submitServerJoin(server) : submitRobotJoin()));
  };

  return {
    pending,
    actionError,
    setError,
    problem,
    setProblem,
    answers,
    offerCode,
    relayRetrying,
    submit,
  };
}
