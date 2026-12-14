import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { KeyRound, X } from "lucide-react";
import { ApiError } from "../../api";
import { overlayContainer } from "../../utils/overlayContainer";
import { machinesApi, nodeJoinsApi, robotModelsApi, type RobotModelItem } from "../api";
import { trapFocus, useNodeDialog } from "../components/dialogKeyboard";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import type { AdmittedMachine, Machine, MachineList } from "../lib/machine";
import {
  joinCredentialGroups,
  joinCredentialProblem,
  joinNumberProblem,
  type JoinCredentialInput,
} from "../lib/machineJoin";
import { sshJoinFailure } from "../lib/siteNodeDisplay";
import {
  RobotClassCredentials,
  RobotProfileFields,
  SelectedMachinesList,
  ServerJoinFields,
  type MachineKindChoice,
  type ServerForm,
} from "./JoinMachinesFields";
import "./JoinMachinesDialog.css";

// Confirms the batch before admitting it: one password block per NodeClass, because every machine of a class logs in
// with the same accounts. A stored password may be kept by leaving the field empty; a new one is written to the class
// and used for this join. Nothing typed here is read back.
export function JoinMachinesDialog({
  zh,
  clusterID,
  clusterName,
  machines,
  classes,
  labels,
  canSubmitMachines,
  onClose,
  onJoined,
  onUseCode,
}: {
  zh: boolean;
  clusterID: string;
  clusterName: string;
  machines: Machine[];
  classes: MachineList["classes"];
  labels: Record<string, string>;
  canSubmitMachines: () => boolean;
  onUseCode: () => void;
  onClose: () => void;
  onJoined: () => Promise<unknown> | void;
}) {
  const t = bilingual(zh);
  const [credentials, setCredentials] = useState<Record<string, JoinCredentialInput>>({});
  const [answers, setAnswers] = useState<AdmittedMachine[]>([]);
  const [problem, setProblem] = useState("");
  const [machineType, setMachineType] = useState<MachineKindChoice>(() =>
    machines.every((machine) => machine.machine_type === "Robot")
      ? "Robot"
      : machines.length === 1 && machines[0].machine_type === "Server"
        ? "Server"
        : "Unknown",
  );
  const [nodeClass, setNodeClass] = useState(machines.length === 1 ? machines[0].node_class : "");
  const [numbers, setNumbers] = useState<Record<string, string>>({});
  const [customModel, setCustomModel] = useState("");
  const [models, setModels] = useState<RobotModelItem[]>([]);
  const [server, setServer] = useState<ServerForm>({
    user: "",
    password: "",
    sudo: "",
    nodeName: "",
  });
  const [offerCode, setOfferCode] = useState(false);
  const [relayRetrying, setRelayRetrying] = useState(false);
  const { pending, error: actionError, setError, run } = useAction();
  const passwordRef = useRef<HTMLInputElement>(null);

  const robotClasses = Object.entries(classes).filter(
    ([, item]) => item.kind === "Robot" || Boolean(item.model || item.labels?.["rlark.io/robot-model"]),
  );
  const selectedClass = classes[nodeClass];
  // A machine no class recognises joins under the selected one.
  const unclassified = machines.some((machine) => !machine.node_class);
  const groups = joinCredentialGroups(machines.map((machine) => ({
    ...machine,
    node_class: machine.node_class || nodeClass,
  })).filter((machine) => machine.node_class), classes);
  const selectedMachine = machines.length === 1 ? machines[0] : undefined;
  const model =
    selectedClass?.model ||
    selectedClass?.labels?.["rlark.io/robot-model"] ||
    selectedMachine?.machine_model ||
    "";
  const selectedRobotModel = model || customModel;
  const observedModel = selectedMachine?.observed_identity?.model;
  const observedModelKnown = !observedModel || models.some((item) => item.name === observedModel);

  useEffect(() => {
    void robotModelsApi.list().then((result) => setModels(result.items)).catch(() => setModels([]));
  }, []);
  useEffect(() => {
    setRelayRetrying(false);
    if (!pending || machineType !== "Server") return;
    const timer = window.setTimeout(() => setRelayRetrying(true), 10000);
    return () => window.clearTimeout(timer);
  }, [pending, machineType]);

  useNodeDialog(onClose, pending);
  useEffect(() => { passwordRef.current?.focus(); }, []);

  const update = (name: string, patch: Partial<JoinCredentialInput>) => {
    setCredentials((current) => ({
      ...current,
      [name]: { ...(current[name] ?? { password: "", sudo: "" }), ...patch },
    }));
    setProblem("");
    setError("");
  };

  const validateSubmit = (): string => {
    if (!canSubmitMachines()) {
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
  };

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
      await onJoined();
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
    await onJoined();
    if (result.machines.every((answer) => answer.admitted)) onClose();
  };

  const submit = () => {
    if (pending) return;
    const validationError = validateSubmit();
    if (validationError) {
      setProblem(validationError);
      return;
    }
    setProblem("");
    setAnswers([]);
    setOfferCode(false);
    void run(machineType === "Server" ? submitServerJoin : submitRobotJoin);
  };

  const machineLabel = (name: string) => {
    const machine = machines.find((item) => item.name === name);
    return machine?.serial || machine?.address || name;
  };
  const submitDisabled =
    pending || machineType === "Unknown" || (machineType === "Robot" && groups.length === 0);

  return createPortal(
    <div className="modal-backdrop join-machines-backdrop">
      <section
        className="modal astribot-node-dialog join-machines-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="join-machines-title"
        aria-describedby="join-machines-description"
        aria-busy={pending}
        onKeyDown={trapFocus}
      >
        <header className="astribot-node-dialog-head join-machines-head">
          <span className="astribot-node-dialog-icon join-machines-icon">
            <KeyRound size={19} aria-hidden="true" />
          </span>
          <div className="astribot-node-dialog-heading join-machines-heading">
            <span className="eyebrow">{t("确认入网", "Confirm join")}</span>
            <h2 id="join-machines-title">
              {t(
                `加入 ${machines.length} 台机器`,
                `Join ${machines.length} ${machines.length === 1 ? "machine" : "machines"}`,
              )}
            </h2>
            <p id="join-machines-description">
              {t("目标集群", "Target cluster")} <strong>{clusterName}</strong>
              {t(" · 口令按机型分组填写。", " · Passwords are entered once per NodeClass.")}
            </p>
          </div>
          <button
            type="button"
            className="icon-button"
            onClick={onClose}
            disabled={pending}
            aria-label={t("关闭", "Close")}
          >
            <X size={17} />
          </button>
        </header>

        <div className="modal-body astribot-node-dialog-body join-machines-body">
          <SelectedMachinesList
            machines={machines}
            machineType={machineType}
            numbers={numbers}
            pending={pending}
            zh={zh}
            onNumberChange={(name, value) => {
              setNumbers((current) => ({ ...current, [name]: value }));
              setProblem("");
            }}
          />

          <label className="join-machines-field">
            <span>{t("机器类型", "Machine type")}</span>
            <select
              value={machineType}
              onChange={(event) => {
                setMachineType(event.target.value as MachineKindChoice);
                setProblem("");
              }}
              disabled={pending}
            >
              <option value="Unknown">{t("选择类型", "Choose type")}</option>
              <option value="Robot">Robot · {t("机器人（机型预设）", "robot profile")}</option>
              <option value="Server" disabled={machines.length !== 1}>
                Server · {t("普通服务器（SSH）", "server over SSH")}
              </option>
            </select>
          </label>

          {machineType === "Robot" && (unclassified || machines.length === 1) && (
            <RobotProfileFields
              nodeClass={nodeClass}
              robotClasses={robotClasses}
              model={model}
              customModel={customModel}
              models={models}
              selectedRobotModel={selectedRobotModel}
              observedModel={observedModel}
              observedModelKnown={observedModelKnown}
              pending={pending}
              zh={zh}
              onNodeClassChange={setNodeClass}
              onCustomModelChange={setCustomModel}
            />
          )}

          {machineType === "Server" && selectedMachine && (
            <ServerJoinFields
              machine={selectedMachine}
              server={server}
              pending={pending}
              relayRetrying={relayRetrying}
              zh={zh}
              onChange={(patch) => setServer((current) => ({ ...current, ...patch }))}
            />
          )}

          {machineType === "Robot" && (
            <RobotClassCredentials
              groups={groups}
              credentials={credentials}
              pending={pending}
              passwordRef={passwordRef}
              zh={zh}
              onUpdate={update}
            />
          )}

          {machineType === "Robot" && (
            <div className="join-machines-note">
              <KeyRound size={15} />
              <span>
                {t(
                  "口令保存为该机型的凭据；RLark 只显示是否已录入，不显示内容。下次同机型可留空。",
                  "The password is saved as the class credential. RLark only shows whether it is stored, never its value. Later joins of the class can leave it empty.",
                )}
              </span>
            </div>
          )}
          {machineType === "Server" && (
            <div className="join-machines-note">
              <KeyRound size={15} />
              <span>
                {t(
                  "SSH 口令仅用于此次远程入网，RLark 不会保存。",
                  "The SSH password is used for this join only and is not stored.",
                )}
              </span>
            </div>
          )}

          {problem && (
            <div className="join-machines-error" role="alert">
              {problem}
            </div>
          )}
          {actionError && (
            <div className="join-machines-error" role="alert">
              {actionError}
            </div>
          )}
          {offerCode && (
            <button type="button" className="secondary-button" onClick={onUseCode}>
              {t("改用入网码", "Use a join code")}
            </button>
          )}
          {answers.some((answer) => !answer.admitted) && (
            <div className="join-machines-results" role="alert">
              <strong>{t("部分机器没有提交成功", "Some machines were not admitted")}</strong>
              {answers
                .filter((answer) => !answer.admitted)
                .map((answer) => (
                  <span key={answer.name}>
                    <b>{machineLabel(answer.name)}</b>：{answer.error}
                  </span>
                ))}
            </div>
          )}
          {answers.length > 0 && answers.every((answer) => answer.admitted) && (
            <div className="join-machines-success" role="status">
              {t("已提交，入网在服务端继续。", "Submitted. The join continues on the server.")}
            </div>
          )}
        </div>

        <footer className="join-machines-foot">
          <span>
            {t(
              "密码不会出现在 URL 或日志中。",
              "Passwords never appear in a URL or the logs.",
            )}
          </span>
          <div>
            <button type="button" className="secondary-button" onClick={onClose} disabled={pending}>
              {t("取消", "Cancel")}
            </button>
            <button
              type="button"
              className="primary-button"
              onClick={() => void submit()}
              disabled={submitDisabled}
            >
              {pending ? t("提交中…", "Submitting…") : t("确认加入", "Confirm join")}
            </button>
          </div>
        </footer>
      </section>
    </div>,
    overlayContainer(),
  );
}
