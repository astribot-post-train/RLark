import { useEffect, useState, type Dispatch, type SetStateAction } from "react";
import { ApiError } from "../../api";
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
import { sshJoinFailure } from "../lib/siteNodeDisplay";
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

export function validateJoinSubmit({
  canSubmitMachines,
  machineType,
  machines,
  selectedMachine,
  server,
  unclassified,
  nodeClass,
  selectedRobotModel,
  numbers,
  groups,
  credentials,
  zh,
}: JoinValidationInput): string {
  const t = bilingual(zh);
  if (!canSubmitMachines) {
    return t(
      "所选机器的发现记录已过期或已不可加入。请返回列表重新选择。",
      "A selected machine is no longer recently seen or joinable. Return to the list and select again.",
    );
  }
  if (machineType === "Unknown") {
    return t("请选择机器人或普通服务器。", "Choose Robot or Server.");
  }
  if (machineType === "Server") {
    if (
      !selectedMachine ||
      !server.user.trim() ||
      !server.password ||
      !selectedMachine.host_key ||
      !selectedMachine.host_key_algorithm
    ) {
      return t(
        "单独选择一台带有已扫描 SSH 主机密钥的机器，并填写账号和口令。",
        "Select one machine with a scanned SSH host key and enter its account and password.",
      );
    }
    return "";
  }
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

export function useJoinMachinesSubmit({
  zh,
  clusterID,
  machines,
  labels,
  machineType,
  selectedMachine,
  unclassified,
  nodeClass,
  selectedRobotModel,
  groups,
  credentials,
  numbers,
  server,
  setServer,
  canSubmitMachines,
  onJoined,
  onClose,
}: {
  zh: boolean;
  clusterID: string;
  machines: Machine[];
  labels: Record<string, string>;
  machineType: MachineKindChoice;
  selectedMachine?: Machine;
  unclassified: boolean;
  nodeClass: string;
  selectedRobotModel: string;
  groups: JoinCredentialGroup[];
  credentials: Record<string, JoinCredentialInput>;
  numbers: Record<string, string>;
  server: ServerForm;
  setServer: Dispatch<SetStateAction<ServerForm>>;
  canSubmitMachines: () => boolean;
  onJoined: (joined: string[]) => Promise<unknown>;
  onClose: () => void;
}) {
  const [answers, setAnswers] = useState<AdmittedMachine[]>([]);
  const [problem, setProblem] = useState("");
  const [offerCode, setOfferCode] = useState(false);
  const [relayRetrying, setRelayRetrying] = useState(false);
  const { pending, error: actionError, setError, run } = useAction();

  useEffect(() => {
    setRelayRetrying(false);
    if (!pending || machineType !== "Server") return;
    const timer = window.setTimeout(() => setRelayRetrying(true), 10000);
    return () => window.clearTimeout(timer);
  }, [pending, machineType]);

  const submitServerJoin = async () => {
    if (!selectedMachine?.host_key || !selectedMachine.host_key_algorithm) return;
    try {
      await nodeJoinsApi.create({
        cluster_id: clusterID,
        machine_name: selectedMachine.name,
        machine_type: "Server",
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
      await onJoined([selectedMachine.name]);
      onClose();
    } catch (reason) {
      const reasonName =
        reason instanceof ApiError
          ? (reason.body as { reason?: string } | undefined)?.reason
          : undefined;
      if (reasonName && ["Unreachable", "RelayUnavailable", "RelayRejected"].includes(reasonName)) {
        setOfferCode(true);
      }
      throw new Error(sshJoinFailure(reasonName, (reason as Error).message, zh));
    } finally {
      setServer((current) => ({ ...current, password: "", sudo: "" }));
    }
  };

  const submitRobotJoin = async () => {
    for (const group of groups) {
      const typed = credentials[group.name];
      if (!typed?.password.trim()) continue;
      await machinesApi.setClassAccess(group.name, {
        node_password: typed.password,
        ...(typed.sudo.trim() ? { sudo_password: typed.sudo } : {}),
      });
    }
    const result = await machinesApi.admit({
      cluster_id: clusterID,
      machines: machines.map(({ name }) => ({
        name,
        ...(numbers[name]?.trim() ? { number: Number(numbers[name]) } : {}),
      })),
      machine_type: "Robot",
      ...(nodeClass ? { node_class: nodeClass } : {}),
      ...(selectedRobotModel ? { machine_model: selectedRobotModel } : {}),
      ...(Object.keys(labels).length ? { labels } : {}),
    });
    setAnswers(result.machines);
    await onJoined(result.machines.filter((answer) => answer.admitted).map((answer) => answer.name));
    if (result.machines.every((answer) => answer.admitted)) onClose();
  };

  const submit = () => {
    if (pending) return;
    const validationError = validateJoinSubmit({
      canSubmitMachines: canSubmitMachines(),
      machineType,
      machines,
      selectedMachine,
      server,
      unclassified,
      nodeClass,
      selectedRobotModel,
      numbers,
      groups,
      credentials,
      zh,
    });
    if (validationError) {
      setProblem(validationError);
      return;
    }
    setProblem("");
    setAnswers([]);
    setOfferCode(false);
    void run(machineType === "Server" ? submitServerJoin : submitRobotJoin);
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
