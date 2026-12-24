import { useEffect, useState } from "react";
import { machinesApi, nodeJoinsApi } from "../api";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import type { AdmittedMachine, Machine } from "../lib/machine";
import { joinCredentialProblem, joinNumberProblem } from "../lib/machineJoin";
import { sshJoinFailure, sshJoinFailureReason } from "../lib/joinForm";
import type { JoinMachinesForm, ServerForm } from "./useJoinMachinesForm";

// The machines being joined, as the dialog was opened for them.
type Joining = {
  zh: boolean;
  clusterID: string;
  machines: Machine[];
  labels: Record<string, string>;
  // Asked at the moment of the press.
  canSubmitMachines: () => boolean;
  onJoined: (joined: string[]) => Promise<unknown>;
  onClose: () => void;
};

// A machine with what the Gateway holds its SSH login to: where the scan saw it, and its host key.
type ScannedServer = Machine & { address: string; host_key: string; host_key_algorithm: string };

const isScannedServer = (machine: Machine | undefined): machine is ScannedServer =>
  Boolean(machine?.address && machine.host_key && machine.host_key_algorithm);

// Why the join cannot be sent; without a problem, server is the one to log in to when it is a server's.
type JoinCheck = { problem?: string; server?: ScannedServer };

function checkServerJoin({ selectedMachine, server }: JoinMachinesForm, zh: boolean): JoinCheck {
  if (server.user.trim() && server.password && isScannedServer(selectedMachine)) {
    return { server: selectedMachine };
  }
  return {
    problem: bilingual(zh)(
      "单独选择一台带有已扫描 SSH 主机密钥的机器，并填写账号和口令。",
      "Select one machine with a scanned SSH host key and enter its account and password.",
    ),
  };
}

function robotJoinProblem(
  { unclassified, nodeClass, selectedRobotModel, numbers, groups, credentials }: JoinMachinesForm,
  { machines, zh }: Joining,
): string {
  const t = bilingual(zh);
  const choosesClass = unclassified || machines.length === 1;
  if (choosesClass && (!nodeClass || !selectedRobotModel)) {
    return t("请选择机器人配置和型号。", "Select a robot class profile and model.");
  }
  const ofAnotherClass = (machine: Machine) => machine.node_class && machine.node_class !== nodeClass;
  if (unclassified && machines.some(ofAnotherClass)) {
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

// The dialog offers no submit before the machine type is chosen.
function validateJoinSubmit(form: JoinMachinesForm, joining: Joining): JoinCheck {
  const { zh } = joining;
  if (!joining.canSubmitMachines()) {
    return {
      problem: bilingual(zh)(
        "所选机器的发现记录已过期或已不可加入。请返回列表重新选择。",
        "A selected machine is no longer recently seen or joinable. Return to the list and select again.",
      ),
    };
  }
  return form.machineType === "Server"
    ? checkServerJoin(form, zh)
    : { problem: robotJoinProblem(form, joining) };
}

const relayFailures = ["Unreachable", "RelayUnavailable", "RelayRejected"];

// A new password is written to the class, for this join and the later ones of the class.
async function saveClassPasswords({ groups, credentials }: JoinMachinesForm) {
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
  selectedMachine: ScannedServer,
  server: ServerForm,
) => ({
  cluster_id: clusterID,
  machine_name: selectedMachine.name,
  machine_type: "Server" as const,
  ...(selectedMachine.machine_model ? { machine_model: selectedMachine.machine_model } : {}),
  address: selectedMachine.address,
  port: selectedMachine.port ?? 22,
  host_key: selectedMachine.host_key,
  host_key_algorithm: selectedMachine.host_key_algorithm,
  user: server.user.trim(),
  password: server.password,
  ...(server.sudo ? { sudo_password: server.sudo } : {}),
  ...(server.nodeName.trim() ? { node_name: server.nodeName.trim() } : {}),
});

const robotAdmitRequest = (
  { nodeClass, selectedRobotModel, numbers }: JoinMachinesForm,
  { clusterID, machines, labels }: Joining,
) => ({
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

export function useJoinMachinesSubmit(form: JoinMachinesForm, joining: Joining) {
  const { zh, clusterID, onJoined, onClose } = joining;
  const [answers, setAnswers] = useState<AdmittedMachine[]>([]);
  const [problem, setProblem] = useState("");
  const [offerCode, setOfferCode] = useState(false);
  const { pending, error: actionError, setError, run } = useAction();
  const relayRetrying = useRelayRetrying(pending && form.machineType === "Server");

  const submitServerJoin = async (machine: ScannedServer) => {
    try {
      await nodeJoinsApi.create(serverJoinRequest(clusterID, machine, form.server));
      await onJoined([machine.name]);
      onClose();
    } catch (reason) {
      const reasonName = sshJoinFailureReason(reason);
      if (reasonName && relayFailures.includes(reasonName)) setOfferCode(true);
      throw new Error(sshJoinFailure(reasonName, (reason as Error).message, zh));
    } finally {
      form.setServer((current) => ({ ...current, password: "", sudo: "" }));
    }
  };

  const submitRobotJoin = async () => {
    await saveClassPasswords(form);
    const result = await machinesApi.admit(robotAdmitRequest(form, joining));
    setAnswers(result.machines);
    await onJoined(result.machines.filter((answer) => answer.admitted).map((answer) => answer.name));
    if (result.machines.every((answer) => answer.admitted)) onClose();
  };

  const submit = () => {
    const { problem: validationError, server } = validateJoinSubmit(form, joining);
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
