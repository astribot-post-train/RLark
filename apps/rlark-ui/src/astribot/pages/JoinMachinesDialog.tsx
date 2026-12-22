import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { KeyRound, X } from "lucide-react";
import { overlayContainer } from "../../utils/overlayContainer";
import { robotModelsApi, type RobotModelItem } from "../api";
import { trapFocus, useNodeDialog } from "../components/dialogKeyboard";
import { bilingual } from "../i18n";
import type { Machine, MachineList } from "../lib/machine";
import { joinCredentialGroups, type JoinCredentialInput } from "../lib/machineJoin";
import {
  JoinMachinesFeedback,
  RobotClassCredentials,
  RobotProfileFields,
  SelectedMachinesList,
  ServerJoinFields,
  type MachineKindChoice,
  type ServerForm,
} from "./JoinMachinesFields";
import { useJoinMachinesSubmit } from "./useJoinMachinesSubmit";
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
  onJoined: (joined: string[]) => Promise<unknown>;
}) {
  const t = bilingual(zh);
  const [credentials, setCredentials] = useState<Record<string, JoinCredentialInput>>({});
  const [machineType, setMachineType] = useState<MachineKindChoice>(() =>
    machines.every((machine) => machine.machine_type === "Robot")
      ? "Robot"
      : machines.length === 1 && machines[0].machine_type === "Server"
        ? "Server"
        : "Unknown",
  );
  const [pickedClass, setPickedClass] = useState("");
  const nodeClass = pickedClass || (machines.length === 1 ? machines[0].node_class : "");
  const [numbers, setNumbers] = useState<Record<string, string>>({});
  const [customModel, setCustomModel] = useState("");
  const [models, setModels] = useState<RobotModelItem[]>();
  const [modelsError, setModelsError] = useState("");
  const [server, setServer] = useState<ServerForm>({
    user: "",
    password: "",
    sudo: "",
    nodeName: "",
  });
  const passwordRef = useRef<HTMLInputElement>(null);

  const robotClasses = Object.entries(classes).filter(
    ([, item]) => item.kind === "Robot" || Boolean(item.model || item.labels?.["rlark.io/robot-model"]),
  );
  const selectedClass = classes[nodeClass];
  // A machine no class recognises joins under the selected one.
  const unclassified = machines.some((machine) => !machine.node_class);
  const groups = joinCredentialGroups(
    machines
      .map((machine) => ({
        ...machine,
        node_class: machine.node_class || nodeClass,
      }))
      .filter((machine) => machine.node_class),
    classes,
  );
  const selectedMachine = machines.length === 1 ? machines[0] : undefined;
  const model =
    selectedClass?.model ||
    selectedClass?.labels?.["rlark.io/robot-model"] ||
    selectedMachine?.machine_model ||
    "";
  const selectedRobotModel = model || customModel;
  const observedModel = selectedMachine?.observed_identity?.model;
  const observedModelUnknown =
    Boolean(observedModel) && models?.some((item) => item.name === observedModel) === false;

  const {
    pending,
    actionError,
    setError,
    problem,
    setProblem,
    answers,
    offerCode,
    relayRetrying,
    submit,
  } = useJoinMachinesSubmit({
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
  });

  useEffect(() => {
    robotModelsApi.list().then(
      (result) => setModels(result.items),
      (reason: unknown) => setModelsError((reason as Error).message),
    );
  }, []);
  useNodeDialog(onClose, pending);
  useEffect(() => {
    passwordRef.current?.focus();
  }, []);

  const update = (name: string, patch: Partial<JoinCredentialInput>) => {
    setCredentials((current) => ({
      ...current,
      [name]: { ...(current[name] ?? { password: "", sudo: "" }), ...patch },
    }));
    setProblem("");
    setError("");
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
              models={models ?? []}
              modelsError={modelsError}
              selectedRobotModel={selectedRobotModel}
              observedModel={observedModel}
              observedModelUnknown={observedModelUnknown}
              pending={pending}
              zh={zh}
              onNodeClassChange={setPickedClass}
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

          <JoinMachinesFeedback
            machineType={machineType}
            machines={machines}
            problem={problem}
            actionError={actionError}
            offerCode={offerCode}
            answers={answers}
            zh={zh}
            onUseCode={onUseCode}
          />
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
