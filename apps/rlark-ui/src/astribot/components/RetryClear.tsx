import { useState } from "react";
import { bilingual } from "../i18n";
import "./provision.css";

interface RetryClearProps {
  zh: boolean;
  view: { canRetry: boolean; retryNeedsPassword: boolean; canClear: boolean; clearReachesMachine: boolean };
  // The account the machine was logged in to with, unless another is typed.
  user: string;
  pending: boolean;
  run: (work: () => Promise<unknown>) => Promise<void>;
  retry: (user: string, password: string, sudoPassword?: string) => Promise<unknown>;
  clear: (user: string, password: string, machineGone: boolean, sudoPassword?: string) => Promise<unknown>;
  clearNote: string;
  clearLabel: string;
  // What clearing logs in to the machine for, and (a cluster's machine) how it came to be gone.
  clearReach: string;
  goneWhy?: string;
  showSudo?: boolean;
}

const blank = { user: "", password: "", sudoPassword: "", machineGone: false };
type Typed = typeof blank;

// The two forms' own part of the props, with what is typed so far.
interface FormProps extends Pick<RetryClearProps, "zh" | "view" | "pending" | "showSudo"> {
  typed: Typed;
  type: (patch: Partial<Typed>) => void;
  onSend: () => void;
}

// Under a cluster's making or an SSH join that does not run: retry from the stage it stopped at, or clear it. The
// account and password typed here are sent with that one request and forgotten.
export function RetryClear({
  zh, view, user, pending, run, retry, clear, clearNote, clearLabel, clearReach, goneWhy = "", showSudo = false,
}: RetryClearProps) {
  const [typed, setTyped] = useState(blank);
  const account = typed.user || user;
  const send = (work: () => Promise<unknown>) =>
    void run(async () => {
      await work();
      setTyped(blank);
    });
  const form = { zh, view, pending, showSudo, typed, type: (patch: Partial<Typed>) => setTyped((current) => ({ ...current, ...patch })) };
  return (
    <>
      {view.canRetry && (
        <RetryForm {...form} account={account} onSend={() => send(() => retry(account, typed.password, typed.sudoPassword))} />
      )}
      {view.canClear && (
        <ClearForm
          {...form} note={clearNote} label={clearLabel} reach={clearReach} goneWhy={goneWhy}
          onSend={() => send(() => clear(account, typed.machineGone ? "" : typed.password, typed.machineGone, typed.sudoPassword))}
        />
      )}
    </>
  );
}

function RetryForm({ zh, view, pending, showSudo, typed, type, account, onSend }: FormProps & { account: string }) {
  const t = bilingual(zh);
  return (
    <form
      className="cert-form provision-retry"
      onSubmit={(event) => {
        event.preventDefault();
        onSend();
      }}
    >
      {view.retryNeedsPassword && (
        <>
          <label>
            <span>{t("SSH 账号", "SSH account")}</span>
            <input value={account} onChange={(event) => type({ user: event.target.value })} />
          </label>
          {showSudo && <SudoField zh={zh} typed={typed} type={type} />}
          <label>
            <span>{t("SSH 密码（这一步要重新登录机器）", "SSH password (this stage logs in again)")}</span>
            <PasswordInput value={typed.password} onChange={(password) => type({ password })} />
          </label>
        </>
      )}
      <button type="submit" className="primary-button" disabled={pending || (view.retryNeedsPassword && !typed.password)}>
        {t("从这一步重试", "Retry from this stage")}
      </button>
    </form>
  );
}

function ClearForm({ zh, view, pending, showSudo, typed, type, note, label, reach, goneWhy, onSend }: FormProps & {
  note: string; label: string; reach: string; goneWhy: string;
}) {
  const t = bilingual(zh);
  const logsIn = view.clearReachesMachine && !typed.machineGone;
  return (
    <div className="provision-clear">
      <small>{note}</small>
      <div className="cert-form">
        {/* A retry that logs in asks for the same password above. */}
        {logsIn && !view.retryNeedsPassword && (
          <label>
            <span>{t(`SSH 密码（${reach}）`, `SSH password (${reach})`)}</span>
            <PasswordInput value={typed.password} onChange={(password) => type({ password })} />
          </label>
        )}
        {logsIn && showSudo && <SudoField zh={zh} typed={typed} type={type} />}
        {view.clearReachesMachine && (
          <label className="provision-clear-gone">
            <input type="checkbox" checked={typed.machineGone} onChange={(event) => type({ machineGone: event.target.checked })} />
            <span>
              {t(`机器已经不在了${goneWhy}：只清 AstriGuard 里的记录`, `The machine is gone${goneWhy}: clear AstriGuard's records only`)}
            </span>
          </label>
        )}
        <button type="button" className="secondary-button danger" disabled={pending || (logsIn && !typed.password)} onClick={onSend}>
          {label}
        </button>
      </div>
    </div>
  );
}

function SudoField({ zh, typed, type }: Pick<FormProps, "zh" | "typed" | "type">) {
  return (
    <label>
      <span>
        {bilingual(zh)("sudo 密码（不同于 SSH 时填写）", "sudo password (when different from SSH)")}
        <PasswordInput value={typed.sudoPassword} onChange={(sudoPassword) => type({ sudoPassword })} />
      </span>
    </label>
  );
}

function PasswordInput({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  return <input type="password" autoComplete="new-password" value={value} onChange={(event) => onChange(event.target.value)} />;
}
