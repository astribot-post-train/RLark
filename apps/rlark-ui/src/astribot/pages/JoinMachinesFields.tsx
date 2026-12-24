import type { InputHTMLAttributes, RefObject } from "react";
import { OptionSelect, type Option } from "../components/OptionSelect";
import { bilingual } from "../i18n";
import type { Machine } from "../lib/machine";
import { nodeClassLabel, robotClasses, type NodeClasses } from "../lib/nodeClass";
import type { JoinMachinesForm, MachineKindChoice, ServerForm } from "./useJoinMachinesForm";

export function TextField({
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
        <OptionSelect
          value={form.nodeClass}
          options={[
            ["", t("选择 NodeClass", "Select NodeClass")],
            ...robotClasses(classes).map(([name, item]): Option<string> => [
              name,
              [nodeClassLabel(name), item.model].filter(Boolean).join(" · "),
            ]),
          ]}
          onChange={form.setPickedClass}
          disabled={pending}
        />
      </label>
      <label className="join-machines-field astribot-input-group">
        <span>{t("机器人型号", "Robot model")}</span>
        {form.model ? (
          <input value={form.model} readOnly aria-label={t("NodeClass 型号", "NodeClass model")} />
        ) : (
          <OptionSelect
            value={form.customModel}
            options={[
              ["", t("选择型号", "Select model")],
              ...form.models.map((item): Option<string> => [item.name, item.displayName || item.name]),
            ]}
            onChange={form.setCustomModel}
            disabled={pending}
          />
        )}
        <ModelProblems form={form} zh={zh} />
      </label>
    </>
  );
}

// The machine as the scan saw it: its address and the SSH host key it is held to.
function ServerIdentity({ machine }: { machine: Machine }) {
  return (
    <>
      <div className="join-machines-class-head">
        <strong>{machine.serial || machine.name}</strong>
        <span className="mono">
          {machine.address}:{machine.port ?? 22}
        </span>
      </div>
      <small className="join-machines-fingerprint">
        {machine.host_key_algorithm} · {machine.host_key}
      </small>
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
  const field = (name: keyof ServerForm) => ({
    value: server[name],
    onText: (value: string) => onChange({ [name]: value }),
    disabled: pending,
  });
  return (
    <section className="join-machines-class">
      <ServerIdentity machine={machine} />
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
        <TextField {...field("user")} label={t("SSH 账号", "SSH account")} />
        <TextField
          {...field("password")}
          label={t("SSH 口令", "SSH password")}
          type="password"
          autoComplete="new-password"
        />
        <TextField
          {...field("sudo")}
          label={t("sudo 口令（可选）", "sudo password (optional)")}
          type="password"
          autoComplete="new-password"
        />
        <TextField {...field("nodeName")} label={t("节点名（可选）", "Node name (optional)")} />
      </div>
    </section>
  );
}
