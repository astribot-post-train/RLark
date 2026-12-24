import type { ReactNode, RefObject } from "react";
import { KeyRound, ShieldCheck } from "lucide-react";
import { StatusPill } from "../components/StatusPill";
import { TextField } from "../components/TextField";
import { bilingual } from "../i18n";
import type { JoinCredentialGroup, JoinCredentialInput } from "../lib/joinMachinesInput";
import { nodeClassLabel } from "../lib/nodeClass";
import { machineFieldClass } from "./JoinMachinesFields";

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
      <StatusPill tone={tone}>{state}</StatusPill>
    </div>
  );
}

function loginPasswordTexts(stored: boolean, zh: boolean) {
  const t = bilingual(zh);
  if (stored) {
    return {
      placeholder: t("已保存；留空继续使用", "Stored; leave empty to keep it"),
      hint: t(
        "留空使用已保存的机型凭据；填写会覆盖并保存。",
        "Leave empty to use the stored class credential; typing a value replaces and saves it.",
      ),
    };
  }
  return {
    placeholder: t("必填：该机型还没有口令", "Required: no password is stored"),
    hint: t(
      "该机型还没有 x86 登录口令，填写后才能加入。",
      "This class has no x86 password yet; enter one to join.",
    ),
  };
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
  const secret = {
    className: machineFieldClass,
    type: "password",
    maxLength: 256,
    autoComplete: "new-password",
    disabled: pending,
  };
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
        {...loginPasswordTexts(stored, zh)}
        label={t("x86 登录口令", "x86 login password")}
        inputRef={passwordRef}
        value={typed.password}
        onChange={(event) => onUpdate({ password: event.target.value })}
      />
      <TextField
        {...secret}
        label={t("sudo 口令（可选）", "sudo password (optional)")}
        value={typed.sudo}
        placeholder={t("与登录口令相同则留空", "Same as the login password when empty")}
        onChange={(event) => onUpdate({ sudo: event.target.value })}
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
