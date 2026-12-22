import { useState } from "react";
import { ChevronDown, KeyRound } from "lucide-react";
import { machinesApi } from "../api";
import { useAction } from "../components/useAction";
import { classPasswordLabel, type NodeClassAccess } from "../lib/machine.js";

function ClassPasswords({
  zh,
  name,
  access,
  onSaved,
}: {
  zh: boolean;
  name: string;
  access: NodeClassAccess;
  onSaved: () => Promise<unknown>;
}) {
  const [editing, setEditing] = useState(false);
  const [password, setPassword] = useState("");
  const [sudo, setSudo] = useState("");
  const { pending, error, run } = useAction();
  const open = editing || !access.node.configured;

  const save = () =>
    run(async () => {
      await machinesApi.setClassAccess(name, {
        node_password: password,
        ...(sudo ? { sudo_password: sudo } : {}),
      });
      setPassword("");
      setSudo("");
      setEditing(false);
      await onSaved();
    });

  return (
    <div className="join-class-access">
      <div className="join-class-access-state">
        <strong>{zh ? `机型 ${name}` : `Class ${name}`}</strong>
        <span>
          {zh ? "Orin 口令：" : "Entry device password: "}
          <span className={access.entry.configured ? "" : "join-missing"}>
            {classPasswordLabel(access.entry, zh)}
          </span>
        </span>
        <span>
          {zh ? "x86 口令：" : "Computer password: "}
          <span className={access.node.configured ? "" : "join-missing"}>
            {classPasswordLabel(access.node, zh)}
          </span>
        </span>
        {access.node.configured && !editing && (
          <button type="button" className="secondary-button" onClick={() => setEditing(true)}>
            {zh ? "更改" : "Change"}
          </button>
        )}
      </div>
      {!access.entry.configured && (
        <small className="muted">
          {zh
            ? `Orin 口令在“密钥”里的 ${access.entry.secret}（键 ${access.entry.key}）录入。`
            : `The entry device's password is entered under Secrets, in ${access.entry.secret} (key ${access.entry.key}).`}
        </small>
      )}
      {open && (
        <form
          onSubmit={(event) => {
            event.preventDefault();
            void save();
          }}
        >
          <div className="form-grid astribot-input-group">
            <label>
              {zh ? "x86 登录口令" : "Computer login password"}
              <input
                type="password"
                value={password}
                onChange={(event) => setPassword(event.target.value)}
                maxLength={256}
                autoComplete="new-password"
              />
            </label>
            <label>
              {zh ? "sudo 口令（和登录口令相同就不填）" : "sudo password (empty: the login password)"}
              <input
                type="password"
                value={sudo}
                onChange={(event) => setSudo(event.target.value)}
                maxLength={256}
                autoComplete="new-password"
              />
            </label>
          </div>
          <small className="muted">
            {zh
              ? "每个机型填一次，存进 RLark 的密钥，之后只显示有没有、不显示内容。没填之前 RLark 不登录这个机型的机器，它们也不能勾选。"
              : "Entered once for the class and kept as an RLark secret; afterwards only whether it is there is shown. Until then RLark logs in to no machine of the class and none can be ticked."}
          </small>
          {error && (
            <div className="cert-error" role="alert">
              {error}
            </div>
          )}
          <div className="join-node-actions">
            {editing && (
              <button
                type="button"
                className="secondary-button"
                onClick={() => {
                  setEditing(false);
                  setPassword("");
                  setSudo("");
                }}
                disabled={pending}
              >
                {zh ? "取消" : "Cancel"}
              </button>
            )}
            <button type="submit" className="primary-button" disabled={pending || !password}>
              {pending ? (zh ? "保存中…" : "Saving…") : zh ? "保存" : "Save"}
            </button>
          </div>
        </form>
      )}
    </div>
  );
}

export function ClassCredentialsPanel({
  zh,
  scanClasses,
  onSaved,
}: {
  zh: boolean;
  scanClasses: Array<{ name: string; access: NodeClassAccess }>;
  onSaved: () => Promise<unknown>;
}) {
  const [accessOpen, setAccessOpen] = useState<boolean>();
  const allClassesConfigured =
    scanClasses.length > 0 && scanClasses.every(({ access }) => access.node.configured);
  const open = accessOpen ?? (scanClasses.length > 0 && !allClassesConfigured);
  const statusText = allClassesConfigured
    ? zh
      ? "凭据已配置"
      : "Credentials configured"
    : scanClasses.length
      ? zh
        ? "有未配置"
        : "Needs setup"
      : zh
        ? "无凭据"
        : "No credentials";

  return (
    <details
      className={`join-class-access-panel astribot-disclosure${allClassesConfigured ? " is-ready" : scanClasses.length ? " is-warn" : ""}`}
      open={open}
    >
      {/* Only a click is the operator's choice: a toggle event also fires when the panel opens by itself. */}
      <summary
        onClick={(event) => {
          event.preventDefault();
          setAccessOpen(!open);
        }}
      >
        <span className="join-class-access-title">
          <KeyRound size={14} />
          {zh ? "机型登录凭据" : "Scanned-machine credentials"}
        </span>
        <span className="join-class-access-summary">
          {scanClasses.length
            ? scanClasses
                .map(({ name, access }) => {
                  const label = name === "s1u" ? "S1U" : name;
                  const state = access.node.configured
                    ? zh
                      ? "已配置"
                      : "configured"
                    : zh
                      ? "未配置"
                      : "missing";
                  return `${label} ${state}`;
                })
                .join(" · ")
            : zh
              ? "没有声明登录方式的机型"
              : "No NodeClass declares access"}
        </span>
        <span className="join-class-access-state">
          <span className={`status ${allClassesConfigured ? "status-online" : "status-pending"}`}>
            <i />
            {statusText}
          </span>
          <ChevronDown className="astribot-disclosure-chevron" size={14} aria-hidden="true" />
        </span>
      </summary>
      <div className="join-class-access-body">
        {scanClasses.length ? (
          scanClasses.map(({ name, access }) => (
            <ClassPasswords key={name} zh={zh} name={name} access={access} onSaved={onSaved} />
          ))
        ) : (
          <p className="muted">
            {zh
              ? "没有声明登录方式的机型；扫描到的机器无法自动登录。"
              : "No NodeClass declares how to log in; scanned machines cannot be joined automatically."}
          </p>
        )}
        <p className="join-class-access-note">
          {zh
            ? "手动添加的普通电脑/GPU 不使用机型凭据；它们用 SSH 表单里的账号和口令。"
            : "Manually added computers/GPUs do not use class credentials; their SSH account and password are in the SSH form."}
        </p>
      </div>
    </details>
  );
}
