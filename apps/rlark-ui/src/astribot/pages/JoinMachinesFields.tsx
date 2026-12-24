import type { InputHTMLAttributes, ReactNode, RefObject } from "react";
import { KeyRound, ShieldCheck } from "lucide-react";
import { bilingual } from "../i18n";
import type { Machine } from "../lib/machine";
import type { JoinCredentialGroup, JoinCredentialInput } from "../lib/joinMachinesInput";
import { nodeClassLabel, robotClasses, type NodeClasses } from "../lib/nodeClass";
import type { JoinMachinesForm, MachineKindChoice, ServerForm } from "./useJoinMachinesForm";
import type { useJoinMachinesSubmit } from "./useJoinMachinesSubmit";

function TextField({
  label,
  hint,
  inputRef,
  onText,
  ...input
}: {
  label: string;
  hint?: string;
  inputRef?: RefObject<HTMLInputElement | null>;
  onText: (value: string) => void;
} & InputHTMLAttributes<HTMLInputElement>) {
  return (
    <label className="join-machines-field astribot-input-group">
      <span>{label}</span>
      <input ref={inputRef} onChange={(event) => onText(event.target.value)} {...input} />
      {hint && <small>{hint}</small>}
    </label>
  );
}

function MachineNumberInput({
  machine,
  value,
  pending,
  zh,
  onChange,
}: {
  machine: Machine;
  value: string;
  pending: boolean;
  zh: boolean;
  onChange: (value: string) => void;
}) {
  const t = bilingual(zh);
  const serialNumber = machine.body_serial?.slice(-3);
  return (
    <input
      value={value}
      inputMode="numeric"
      maxLength={3}
      autoComplete="off"
      disabled={pending}
      placeholder={
        serialNumber
          ? t(`${serialNumber}（本体 SN）`, `${serialNumber} (body SN)`)
          : t("号（空：第一个空号）", "Number (empty: first free)")
      }
      aria-label={t(
        `${machine.address} 的号：SN 后三位`,
        `Number of ${machine.address}: last three digits of its SN`,
      )}
      onChange={(event) => onChange(event.target.value)}
    />
  );
}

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
  const robot = machineType === "Robot";
  return (
    <div className="join-machines-selected">
      {machines.map((machine) => (
        <div className="join-machines-row" key={machine.name}>
          <span className="mono">{machine.address || machine.name}</span>
          <span className="mono" title={machine.host_key}>
            {machine.mac || machine.host_key || "—"}
          </span>
          <small title={machine.host_key}>{machine.body_serial || machine.serial || machine.banner}</small>
          {robot && machine.node_name && <strong>{machine.node_name}</strong>}
          {robot && !machine.node_name && (
            <MachineNumberInput
              machine={machine}
              value={numbers[machine.name] ?? ""}
              pending={pending}
              zh={zh}
              onChange={(value) => onNumberChange(machine.name, value)}
            />
          )}
        </div>
      ))}
      {robot && (
        <small>
          {bilingual(zh)(
            "读到本体 SN 的机器不用填号，取 SN 后三位。手填的号也是 SN 后三位：节点和 Station 按它命名，入网后不变。请按 MAC 或主机指纹核对机器。",
            "A machine whose body SN was read takes the SN's last three digits; one you enter is the same digits. Its node and Station are named by it and keep it. Check each machine by its MAC or host key.",
          )}
        </small>
      )}
    </div>
  );
}

function ModelProblems({ form, zh }: { form: JoinMachinesForm; zh: boolean }) {
  const t = bilingual(zh);
  const { modelsError, observedModel, observedModelUnknown, selectedRobotModel } = form;
  const mismatch = observedModel && selectedRobotModel && observedModel !== selectedRobotModel;
  return (
    <>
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
      {mismatch && (
        <small className="join-machines-error">
          {t(
            `配置型号 ${selectedRobotModel} 与观测型号 ${observedModel} 不匹配。`,
            `Selected model ${selectedRobotModel} does not match observed model ${observedModel}.`,
          )}
        </small>
      )}
    </>
  );
}

export function RobotProfileFields({
  form,
  classes,
  pending,
  zh,
}: {
  form: JoinMachinesForm;
  classes: NodeClasses;
  pending: boolean;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <>
      <label className="join-machines-field astribot-input-group">
        <span>{t("机器人配置", "Robot class profile")}</span>
        <select
          value={form.nodeClass}
          onChange={(event) => form.setPickedClass(event.target.value)}
          disabled={pending}
        >
          <option value="">{t("选择 NodeClass", "Select NodeClass")}</option>
          {robotClasses(classes).map(([name, item]) => (
            <option value={name} key={name}>
              {nodeClassLabel(name)}
              {item.model ? ` · ${item.model}` : ""}
            </option>
          ))}
        </select>
      </label>
      <label className="join-machines-field astribot-input-group">
        <span>{t("机器人型号", "Robot model")}</span>
        {form.model ? (
          <input value={form.model} readOnly aria-label={t("NodeClass 型号", "NodeClass model")} />
        ) : (
          <select
            value={form.customModel}
            onChange={(event) => form.setCustomModel(event.target.value)}
            disabled={pending}
          >
            <option value="">{t("选择型号", "Select model")}</option>
            {form.models.map((item) => (
              <option value={item.name} key={item.name}>
                {item.displayName || item.name}
              </option>
            ))}
          </select>
        )}
        <ModelProblems form={form} zh={zh} />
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
          {relayRetrying
            ? t("直连失败，正在通过站点中继重试", "Direct SSH failed. Retrying through the site relay.")
            : t("正在尝试直连 SSH…", "Trying direct SSH…")}
        </p>
      )}
      <div className="join-machines-server-grid">
        <TextField
          label={t("SSH 账号", "SSH account")}
          value={server.user}
          onText={(user) => onChange({ user })}
          disabled={pending}
        />
        <TextField
          label={t("SSH 口令", "SSH password")}
          type="password"
          autoComplete="new-password"
          value={server.password}
          onText={(password) => onChange({ password })}
          disabled={pending}
        />
        <TextField
          label={t("sudo 口令（可选）", "sudo password (optional)")}
          type="password"
          autoComplete="new-password"
          value={server.sudo}
          onText={(sudo) => onChange({ sudo })}
          disabled={pending}
        />
        <TextField
          label={t("节点名（可选）", "Node name (optional)")}
          value={server.nodeName}
          onText={(nodeName) => onChange({ nodeName })}
          disabled={pending}
        />
      </div>
    </section>
  );
}

function CredentialState({
  icon,
  label,
  tone,
  state,
}: {
  icon: ReactNode;
  label: string;
  tone: string;
  state: string;
}) {
  return (
    <div className="join-machines-credential">
      <span>
        {icon}
        {label}
      </span>
      <span className={`status ${tone}`}>
        <i />
        {state}
      </span>
    </div>
  );
}

function ClassCredentials({
  group: { name, machines, access },
  typed = { password: "", sudo: "" },
  pending,
  passwordRef,
  zh,
  onUpdate,
}: {
  group: JoinCredentialGroup;
  typed?: JoinCredentialInput;
  pending: boolean;
  passwordRef?: RefObject<HTMLInputElement | null>;
  zh: boolean;
  onUpdate: (patch: Partial<JoinCredentialInput>) => void;
}) {
  const t = bilingual(zh);
  const stored = Boolean(access?.node.configured);
  const entryConfigured = Boolean(access?.entry.configured);
  const missing = t("未配置", "Not configured");
  const password = stored
    ? {
        placeholder: t("已保存；留空继续使用", "Stored; leave empty to keep it"),
        hint: t(
          "留空使用已保存的机型凭据；填写会覆盖并保存。",
          "Leave empty to use the stored class credential; typing a value replaces and saves it.",
        ),
      }
    : {
        placeholder: t("必填：该机型还没有口令", "Required: no password is stored"),
        hint: t(
          "该机型还没有 x86 登录口令，填写后才能加入。",
          "This class has no x86 password yet; enter one to join.",
        ),
      };
  const secret = { type: "password", maxLength: 256, autoComplete: "new-password", disabled: pending };
  return (
    <section className="join-machines-class">
      <div className="join-machines-class-head">
        <strong>{nodeClassLabel(name)}</strong>
        <span>{t(`${machines.length} 台`, `${machines.length} machines`)}</span>
      </div>
      <CredentialState
        icon={<ShieldCheck size={14} />}
        label={t("Orin 入口口令", "Entry-device password")}
        tone={entryConfigured ? "status-online" : "status-failed"}
        state={entryConfigured ? t("已配置", "Configured") : missing}
      />
      <CredentialState
        icon={<KeyRound size={14} />}
        label={t("x86 登录口令", "x86 password")}
        tone={stored ? "status-online" : "status-pending"}
        state={stored ? t("已保存", "Stored") : missing}
      />
      <TextField
        {...secret}
        {...password}
        label={t("x86 登录口令", "x86 login password")}
        inputRef={passwordRef}
        value={typed.password}
        onText={(value) => onUpdate({ password: value })}
      />
      <TextField
        {...secret}
        label={t("sudo 口令（可选）", "sudo password (optional)")}
        value={typed.sudo}
        placeholder={t("与登录口令相同则留空", "Same as the login password when empty")}
        onText={(sudo) => onUpdate({ sudo })}
      />
    </section>
  );
}

export function RobotClassCredentials({
  groups,
  credentials,
  passwordRef,
  onUpdate,
  ...shared
}: {
  groups: JoinCredentialGroup[];
  credentials: Record<string, JoinCredentialInput>;
  pending: boolean;
  passwordRef: RefObject<HTMLInputElement | null>;
  zh: boolean;
  onUpdate: (name: string, patch: Partial<JoinCredentialInput>) => void;
}) {
  return groups.map((group, index) => (
    <ClassCredentials
      key={group.name}
      group={group}
      typed={credentials[group.name]}
      passwordRef={index === 0 ? passwordRef : undefined}
      onUpdate={(patch) => onUpdate(group.name, patch)}
      {...shared}
    />
  ));
}

export function JoinMachinesFeedback({
  machineType,
  machines,
  submission: { problem, actionError, offerCode, answers },
  zh,
  onUseCode,
}: {
  machineType: MachineKindChoice;
  machines: Machine[];
  submission: ReturnType<typeof useJoinMachinesSubmit>;
  zh: boolean;
  onUseCode: () => void;
}) {
  const t = bilingual(zh);
  const notes = {
    Unknown: "",
    Robot: t(
      "口令保存为该机型的凭据；RLark 只显示是否已录入，不显示内容。下次同机型可留空。",
      "The password is saved as the class credential. RLark only shows whether it is stored, never its value. Later joins of the class can leave it empty.",
    ),
    Server: t(
      "SSH 口令仅用于此次远程入网，RLark 不会保存。",
      "The SSH password is used for this join only and is not stored.",
    ),
  };
  const refused = answers.filter((answer) => !answer.admitted);
  const machineLabel = (name: string) => {
    const machine = machines.find((item) => item.name === name);
    return machine?.serial || machine?.address || name;
  };
  return (
    <>
      {notes[machineType] && (
        <div className="join-machines-note">
          <KeyRound size={15} />
          <span>{notes[machineType]}</span>
        </div>
      )}
      {[problem, actionError].filter(Boolean).map((text) => (
        <div className="join-machines-error" role="alert" key={text}>
          {text}
        </div>
      ))}
      {offerCode && (
        <button type="button" className="secondary-button" onClick={onUseCode}>
          {t("改用入网码", "Use a join code")}
        </button>
      )}
      {refused.length > 0 && (
        <div className="join-machines-results" role="alert">
          <strong>{t("部分机器没有提交成功", "Some machines were not admitted")}</strong>
          {refused.map((answer) => (
            <span key={answer.name}>
              <b>{machineLabel(answer.name)}</b>：{answer.error}
            </span>
          ))}
        </div>
      )}
      {answers.length > 0 && refused.length === 0 && (
        <div className="join-machines-success" role="status">
          {t("已提交，入网在服务端继续。", "Submitted. The join continues on the server.")}
        </div>
      )}
    </>
  );
}
