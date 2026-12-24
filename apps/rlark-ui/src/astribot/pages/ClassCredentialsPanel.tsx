import { useState } from "react";
import { ChevronDown, KeyRound } from "lucide-react";
import { machinesApi } from "../api";
import { ErrorNotice } from "../components/ErrorNotice";
import { StatusPill } from "../components/StatusPill";
import { useAction } from "../components/useAction";
import { bilingual, type ZhEn } from "../i18n";
import { classPasswordLabel, type NodeClassAccess, type NodeClassPassword } from "../lib/machine.js";
import { nodeClassLabel } from "../lib/nodeClass";

type ScanClass = { name: string; access: NodeClassAccess };

function PasswordInput({
  label,
  value,
  onChange,
}: {
  label: string;
  value: string;
  onChange: (value: string) => void;
}) {
  return (
    <label>
      {label}
      <input
        type="password"
        value={value}
        onChange={(event) => onChange(event.target.value)}
        maxLength={256}
        autoComplete="new-password"
      />
    </label>
  );
}

function PasswordState({ label, password, zh }: { label: string; password: NodeClassPassword; zh: boolean }) {
  return (
    <span>
      {label}
      <span className={password.configured ? "" : "join-missing"}>{classPasswordLabel(password, zh)}</span>
    </span>
  );
}

// The x86 passwords being typed for a class. Closing the form forgets them.
function useClassPassword(name: string, onSaved: () => Promise<unknown>) {
  const [editing, setEditing] = useState(false);
  const [password, setPassword] = useState("");
  const [sudo, setSudo] = useState("");
  const { pending, error, run } = useAction();

  const close = () => {
    setPassword("");
    setSudo("");
    setEditing(false);
  };
  const save = () =>
    run(async () => {
      await machinesApi.setClassAccess(name, {
        node_password: password,
        ...(sudo ? { sudo_password: sudo } : {}),
      });
      close();
      await onSaved();
    });
  return { editing, setEditing, password, setPassword, sudo, setSudo, pending, error, close, save };
}

function ClassPasswordForm({ form, zh }: { form: ReturnType<typeof useClassPassword>; zh: boolean }) {
  const t = bilingual(zh);
  const { editing, password, sudo, pending, error } = form;
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault();
        void form.save();
      }}
    >
      <div className="form-grid astribot-input-group">
        <PasswordInput
          label={t("x86 登录口令", "Computer login password")}
          value={password}
          onChange={form.setPassword}
        />
        <PasswordInput
          label={t("sudo 口令（和登录口令相同就不填）", "sudo password (empty: the login password)")}
          value={sudo}
          onChange={form.setSudo}
        />
      </div>
      <small className="muted">
        {t(
          "每个机型填一次，存进 RLark 的密钥，之后只显示有没有、不显示内容。没填之前 RLark 不登录这个机型的机器，它们也不能勾选。",
          "Entered once for the class and kept as an RLark secret; afterwards only whether it is there is shown. Until then RLark logs in to no machine of the class and none can be ticked.",
        )}
      </small>
      <ErrorNotice message={error} />
      <div className="join-node-actions">
        {editing && (
          <button type="button" className="secondary-button" onClick={form.close} disabled={pending}>
            {t("取消", "Cancel")}
          </button>
        )}
        <button type="submit" className="primary-button" disabled={pending || !password}>
          {pending ? t("保存中…", "Saving…") : t("保存", "Save")}
        </button>
      </div>
    </form>
  );
}

function ClassPasswords({
  zh,
  name,
  access: { entry, node },
  onSaved,
}: ScanClass & {
  zh: boolean;
  onSaved: () => Promise<unknown>;
}) {
  const t = bilingual(zh);
  const form = useClassPassword(name, onSaved);
  return (
    <div className="join-class-access">
      <div className="join-class-access-state">
        <strong>{t(`机型 ${name}`, `Class ${name}`)}</strong>
        <PasswordState label={t("Orin 口令：", "Entry device password: ")} password={entry} zh={zh} />
        <PasswordState label={t("x86 口令：", "Computer password: ")} password={node} zh={zh} />
        {node.configured && !form.editing && (
          <button type="button" className="secondary-button" onClick={() => form.setEditing(true)}>
            {t("更改", "Change")}
          </button>
        )}
      </div>
      {!entry.configured && (
        <small className="muted">
          {t(
            `Orin 口令在“密钥”里的 ${entry.secret}（键 ${entry.key}）录入。`,
            `The entry device's password is entered under Secrets, in ${entry.secret} (key ${entry.key}).`,
          )}
        </small>
      )}
      {(form.editing || !node.configured) && <ClassPasswordForm form={form} zh={zh} />}
    </div>
  );
}

type Credentials = "none" | "missing" | "ready";

const credentialViews: Record<Credentials, { tone: string; status: string; label: ZhEn }> = {
  none: { tone: "", status: "status-pending", label: ["无凭据", "No credentials"] },
  missing: { tone: " is-warn", status: "status-pending", label: ["有未配置", "Needs setup"] },
  ready: { tone: " is-ready", status: "status-online", label: ["凭据已配置", "Credentials configured"] },
};

function credentialsOf(scanClasses: ScanClass[]): Credentials {
  if (scanClasses.length === 0) return "none";
  return scanClasses.every(({ access }) => access.node.configured) ? "ready" : "missing";
}

type PanelProps = { zh: boolean; scanClasses: ScanClass[]; onSaved: () => Promise<unknown> };

function CredentialsBody({ zh, scanClasses, onSaved }: PanelProps) {
  const t = bilingual(zh);
  return (
    <div className="join-class-access-body">
      {scanClasses.map(({ name, access }) => (
        <ClassPasswords key={name} zh={zh} name={name} access={access} onSaved={onSaved} />
      ))}
      {scanClasses.length === 0 && (
        <p className="muted">
          {t(
            "没有声明登录方式的机型；扫描到的机器无法自动登录。",
            "No NodeClass declares how to log in; scanned machines cannot be joined automatically.",
          )}
        </p>
      )}
      <p className="join-class-access-note">
        {t(
          "手动添加的普通电脑/GPU 不使用机型凭据；它们用 SSH 表单里的账号和口令。",
          "Manually added computers/GPUs do not use class credentials; their SSH account and password are in the SSH form.",
        )}
      </p>
    </div>
  );
}

export function ClassCredentialsPanel({ zh, scanClasses, onSaved }: PanelProps) {
  const t = bilingual(zh);
  const [accessOpen, setAccessOpen] = useState<boolean>();
  const credentials = credentialsOf(scanClasses);
  const { tone, status, label } = credentialViews[credentials];
  // Until the operator chooses, the panel is open while a password is missing.
  const open = accessOpen ?? credentials === "missing";
  const classState = ({ name, access }: ScanClass) =>
    `${nodeClassLabel(name)} ${access.node.configured ? t("已配置", "configured") : t("未配置", "missing")}`;

  return (
    <details className={`join-class-access-panel astribot-disclosure${tone}`} open={open}>
      {/* Only a click is the operator's choice: a toggle event also fires when the panel opens by itself. */}
      <summary
        onClick={(event) => {
          event.preventDefault();
          setAccessOpen(!open);
        }}
      >
        <span className="join-class-access-title">
          <KeyRound size={14} />
          {t("机型登录凭据", "Scanned-machine credentials")}
        </span>
        <span className="join-class-access-summary">
          {scanClasses.map(classState).join(" · ") ||
            t("没有声明登录方式的机型", "No NodeClass declares access")}
        </span>
        <span className="join-class-access-state">
          <StatusPill tone={status}>{t(...label)}</StatusPill>
          <ChevronDown className="astribot-disclosure-chevron" size={14} aria-hidden="true" />
        </span>
      </summary>
      <CredentialsBody scanClasses={scanClasses} zh={zh} onSaved={onSaved} />
    </details>
  );
}
