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

// Under a cluster's making or an SSH join that does not run: retry from the stage it stopped at, or clear it. The
// account and password typed here are sent with that one request and forgotten.
export function RetryClear({
  zh, view, user, pending, run, retry, clear, clearNote, clearLabel, clearReach, goneWhy = "", showSudo = false,
}: RetryClearProps) {
  const [retryUser, setRetryUser] = useState("");
  const [password, setPassword] = useState("");
  const [sudoPassword, setSudoPassword] = useState("");
  const [machineGone, setMachineGone] = useState(false);
  const send = (work: () => Promise<unknown>) =>
    run(async () => {
      await work();
      setPassword("");
      setSudoPassword("");
      setRetryUser("");
      setMachineGone(false);
    });

  const t = bilingual(zh);
  const passwordInput = (value: string, set: (value: string) => void) => (
    <input type="password" autoComplete="new-password" value={value} onChange={(event) => set(event.target.value)} />
  );
  const sudoField = showSudo && (
    <label>
      <span>
        {t("sudo 密码（不同于 SSH 时填写）", "sudo password (when different from SSH)")}
        {passwordInput(sudoPassword, setSudoPassword)}
      </span>
    </label>
  );

  return (
    <>
      {view.canRetry && (
        <form
          className="cert-form provision-retry"
          onSubmit={(event) => {
            event.preventDefault();
            void send(() => retry(retryUser || user, password, sudoPassword));
          }}
        >
          {view.retryNeedsPassword && (
            <>
              <label>
                <span>{t("SSH 账号", "SSH account")}</span>
                <input value={retryUser || user} onChange={(event) => setRetryUser(event.target.value)} />
              </label>
              {sudoField}
              <label>
                <span>{t("SSH 密码（这一步要重新登录机器）", "SSH password (this stage logs in again)")}</span>
                {passwordInput(password, setPassword)}
              </label>
            </>
          )}
          <button type="submit" className="primary-button" disabled={pending || (view.retryNeedsPassword && !password)}>
            {t("从这一步重试", "Retry from this stage")}
          </button>
        </form>
      )}
      {view.canClear && (
        <div className="provision-clear">
          <small>{clearNote}</small>
          <div className="cert-form">
            {view.clearReachesMachine && !view.retryNeedsPassword && !machineGone && (
              <label>
                <span>{t(`SSH 密码（${clearReach}）`, `SSH password (${clearReach})`)}</span>
                {passwordInput(password, setPassword)}
              </label>
            )}
            {view.clearReachesMachine && !machineGone && sudoField}
            {view.clearReachesMachine && (
              <label className="provision-clear-gone">
                <input type="checkbox" checked={machineGone} onChange={(event) => setMachineGone(event.target.checked)} />
                <span>
                  {t(`机器已经不在了${goneWhy}：只清 RLark 里的记录`, `The machine is gone${goneWhy}: clear RLark's records only`)}
                </span>
              </label>
            )}
            <button
              type="button"
              className="secondary-button danger"
              disabled={pending || (view.clearReachesMachine && !machineGone && !password)}
              onClick={() => void send(() => clear(retryUser || user, machineGone ? "" : password, machineGone, sudoPassword))}
            >
              {clearLabel}
            </button>
          </div>
        </div>
      )}
    </>
  );
}
