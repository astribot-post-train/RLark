import type { RefObject } from "react";
import { KeyRound, ShieldCheck } from "lucide-react";
import type { RobotModelItem } from "../api";
import { bilingual } from "../i18n";
import type { AdmittedMachine, Machine, MachineList } from "../lib/machine";
import type { joinCredentialGroups, JoinCredentialInput } from "../lib/machineJoin";

export type MachineKindChoice = "Robot" | "Server" | "Unknown";
export type ServerForm = { user: string; password: string; sudo: string; nodeName: string };

const classLabel = (name: string) => (name === "s1u" ? "S1U" : name);

export function SelectedMachinesList({
  machines,
  machineType,
  numbers,
  pending,
  zh,
  onNumberChange,
}: {
  machines: Machine[];
  machineType: MachineKindChoice;
  numbers: Record<string, string>;
  pending: boolean;
  zh: boolean;
  onNumberChange: (name: string, value: string) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="join-machines-selected">
      {machines.map((machine) => {
        const placeholder = machine.body_serial
          ? t(
              `${machine.body_serial.slice(-3)}（本体 SN）`,
              `${machine.body_serial.slice(-3)} (body SN)`,
            )
          : t("号（空：第一个空号）", "Number (empty: first free)");
        return (
          <div className="join-machines-row" key={machine.name}>
            <span className="mono">{machine.address || machine.name}</span>
            <span className="mono" title={machine.host_key}>
              {machine.mac || machine.host_key || "—"}
            </span>
            <small title={machine.host_key}>
              {machine.body_serial || machine.serial || machine.banner || ""}
            </small>
            {machineType === "Robot" &&
              (machine.node_name ? (
                <strong>{machine.node_name}</strong>
              ) : (
                <input
                  value={numbers[machine.name] ?? ""}
                  inputMode="numeric"
                  maxLength={3}
                  autoComplete="off"
                  disabled={pending}
                  placeholder={placeholder}
                  aria-label={t(
                    `${machine.address} 的号：SN 后三位`,
                    `Number of ${machine.address}: last three digits of its SN`,
                  )}
                  onChange={(event) => onNumberChange(machine.name, event.target.value)}
                />
              ))}
          </div>
        );
      })}
      {machineType === "Robot" && (
        <small>
          {t(
            "读到本体 SN 的机器不用填号，取 SN 后三位。手填的号也是 SN 后三位：节点和 Station 按它命名，入网后不变。请按 MAC 或主机指纹核对机器。",
            "A machine whose body SN was read takes the SN's last three digits; one you enter is the same digits. Its node and Station are named by it and keep it. Check each machine by its MAC or host key.",
          )}
        </small>
      )}
    </div>
  );
}

export function RobotProfileFields({
  nodeClass,
  robotClasses,
  model,
  customModel,
  models,
  modelsError,
  selectedRobotModel,
  observedModel,
  observedModelUnknown,
  pending,
  zh,
  onNodeClassChange,
  onCustomModelChange,
}: {
  nodeClass: string;
  robotClasses: [string, MachineList["classes"][string]][];
  model: string;
  customModel: string;
  models: RobotModelItem[];
  modelsError: string;
  selectedRobotModel: string;
  observedModel?: string;
  observedModelUnknown: boolean;
  pending: boolean;
  zh: boolean;
  onNodeClassChange: (value: string) => void;
  onCustomModelChange: (value: string) => void;
}) {
  const t = bilingual(zh);
  return (
    <>
      <label className="join-machines-field">
        <span>{t("机器人配置", "Robot class profile")}</span>
        <select
          value={nodeClass}
          onChange={(event) => onNodeClassChange(event.target.value)}
          disabled={pending}
        >
          <option value="">{t("选择 NodeClass", "Select NodeClass")}</option>
          {robotClasses.map(([name, item]) => (
            <option value={name} key={name}>
              {classLabel(name)}
              {item.model ? ` · ${item.model}` : ""}
            </option>
          ))}
        </select>
      </label>
      <label className="join-machines-field">
        <span>{t("机器人型号", "Robot model")}</span>
        {model ? (
          <input value={model} readOnly aria-label={t("NodeClass 型号", "NodeClass model")} />
        ) : (
          <select
            value={customModel}
            onChange={(event) => onCustomModelChange(event.target.value)}
            disabled={pending}
          >
            <option value="">{t("选择型号", "Select model")}</option>
            {models.map((item) => (
              <option value={item.name} key={item.name}>
                {item.displayName || item.name}
              </option>
            ))}
          </select>
        )}
        {modelsError && (
          <small className="join-machines-error">
            {t(`型号目录读取失败：${modelsError}`, `Could not load the model catalog: ${modelsError}`)}
          </small>
        )}
        {observedModelUnknown && (
          <small className="join-machines-error">
            {t(
              `观测型号 ${observedModel} 不在当前型号目录中。`,
              `Observed model ${observedModel} is not in the current model catalog.`,
            )}
          </small>
        )}
        {observedModel && selectedRobotModel && observedModel !== selectedRobotModel && (
          <small className="join-machines-error">
            {t(
              `配置型号 ${selectedRobotModel} 与观测型号 ${observedModel} 不匹配。`,
              `Selected model ${selectedRobotModel} does not match observed model ${observedModel}.`,
            )}
          </small>
        )}
      </label>
    </>
  );
}

export function ServerJoinFields({
  machine,
  server,
  pending,
  relayRetrying,
  zh,
  onChange,
}: {
  machine: Machine;
  server: ServerForm;
  pending: boolean;
  relayRetrying: boolean;
  zh: boolean;
  onChange: (patch: Partial<ServerForm>) => void;
}) {
  const t = bilingual(zh);
  const statusText = relayRetrying
    ? t("直连失败，正在通过站点中继重试", "Direct SSH failed. Retrying through the site relay.")
    : t("正在尝试直连 SSH…", "Trying direct SSH…");
  return (
    <section className="join-machines-class">
      <div className="join-machines-class-head">
        <strong>{machine.serial || machine.name}</strong>
        <span className="mono">
          {machine.address}:{machine.port ?? 22}
        </span>
      </div>
      <small className="join-machines-fingerprint">
        {machine.host_key_algorithm} · {machine.host_key}
      </small>
      <p className="join-machines-hint">
        {t(
          "直连失败时，Gateway 会通过站点中继重试。",
          "If direct SSH is unreachable, Gateway retries through the site relay.",
        )}
      </p>
      {pending && (
        <p className="site-network-inline-status" role="status">
          {statusText}
        </p>
      )}
      <div className="join-machines-server-grid">
        <label className="join-machines-field">
          <span>{t("SSH 账号", "SSH account")}</span>
          <input
            value={server.user}
            onChange={(event) => onChange({ user: event.target.value })}
            disabled={pending}
          />
        </label>
        <label className="join-machines-field">
          <span>{t("SSH 口令", "SSH password")}</span>
          <input
            type="password"
            autoComplete="new-password"
            value={server.password}
            onChange={(event) => onChange({ password: event.target.value })}
            disabled={pending}
          />
        </label>
        <label className="join-machines-field">
          <span>{t("sudo 口令（可选）", "sudo password (optional)")}</span>
          <input
            type="password"
            autoComplete="new-password"
            value={server.sudo}
            onChange={(event) => onChange({ sudo: event.target.value })}
            disabled={pending}
          />
        </label>
        <label className="join-machines-field">
          <span>{t("节点名（可选）", "Node name (optional)")}</span>
          <input
            value={server.nodeName}
            onChange={(event) => onChange({ nodeName: event.target.value })}
            disabled={pending}
          />
        </label>
      </div>
    </section>
  );
}

export function RobotClassCredentials({
  groups,
  credentials,
  pending,
  passwordRef,
  zh,
  onUpdate,
}: {
  groups: ReturnType<typeof joinCredentialGroups>;
  credentials: Record<string, JoinCredentialInput>;
  pending: boolean;
  passwordRef: RefObject<HTMLInputElement | null>;
  zh: boolean;
  onUpdate: (name: string, patch: Partial<JoinCredentialInput>) => void;
}) {
  const t = bilingual(zh);
  return (
    <>
      {groups.map((group, index) => {
        const typed = credentials[group.name];
        const stored = Boolean(group.access?.node.configured);
        const entryConfigured = Boolean(group.access?.entry.configured);
        const passwordPlaceholder = stored
          ? t("已保存；留空继续使用", "Stored; leave empty to keep it")
          : t("必填：该机型还没有口令", "Required: no password is stored");
        const passwordHint = stored
          ? t(
              "留空使用已保存的机型凭据；填写会覆盖并保存。",
              "Leave empty to use the stored class credential; typing a value replaces and saves it.",
            )
          : t(
              "该机型还没有 x86 登录口令，填写后才能加入。",
              "This class has no x86 password yet; enter one to join.",
            );
        return (
          <section className="join-machines-class" key={group.name}>
            <div className="join-machines-class-head">
              <strong>{classLabel(group.name)}</strong>
              <span>{t(`${group.machines.length} 台`, `${group.machines.length} machines`)}</span>
            </div>
            <div className="join-machines-credential">
              <span>
                <ShieldCheck size={14} />
                {t("Orin 入口口令", "Entry-device password")}
              </span>
              <span className={`status ${entryConfigured ? "status-online" : "status-failed"}`}>
                <i />
                {entryConfigured ? t("已配置", "Configured") : t("未配置", "Not configured")}
              </span>
            </div>
            <div className="join-machines-credential">
              <span>
                <KeyRound size={14} />
                {t("x86 登录口令", "x86 password")}
              </span>
              <span className={`status ${stored ? "status-online" : "status-pending"}`}>
                <i />
                {stored ? t("已保存", "Stored") : t("未配置", "Not configured")}
              </span>
            </div>
            <label className="join-machines-field">
              <span>{t("x86 登录口令", "x86 login password")}</span>
              <input
                ref={index === 0 ? passwordRef : undefined}
                type="password"
                value={typed?.password ?? ""}
                maxLength={256}
                autoComplete="new-password"
                disabled={pending}
                placeholder={passwordPlaceholder}
                onChange={(event) => onUpdate(group.name, { password: event.target.value })}
              />
              <small>{passwordHint}</small>
            </label>
            <label className="join-machines-field">
              <span>{t("sudo 口令（可选）", "sudo password (optional)")}</span>
              <input
                type="password"
                value={typed?.sudo ?? ""}
                maxLength={256}
                autoComplete="new-password"
                disabled={pending}
                placeholder={t("与登录口令相同则留空", "Same as the login password when empty")}
                onChange={(event) => onUpdate(group.name, { sudo: event.target.value })}
              />
            </label>
          </section>
        );
      })}
    </>
  );
}

export function JoinMachinesFeedback({
  machineType,
  machines,
  problem,
  actionError,
  offerCode,
  answers,
  zh,
  onUseCode,
}: {
  machineType: MachineKindChoice;
  machines: Machine[];
  problem: string;
  actionError: string;
  offerCode: boolean;
  answers: AdmittedMachine[];
  zh: boolean;
  onUseCode: () => void;
}) {
  const t = bilingual(zh);
  const machineLabel = (name: string) => {
    const machine = machines.find((item) => item.name === name);
    return machine?.serial || machine?.address || name;
  };
  return (
    <>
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
    </>
  );
}
