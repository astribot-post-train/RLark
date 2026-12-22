import { useEffect, useState } from "react";
import { Eye, EyeOff, LockKeyhole, UserRound } from "lucide-react";
import { withWebBase } from "../lib/webBase";
import { iamText as text } from "./i18n";
import { loadDemoAccounts, type DemoAccount } from "./client";
import { iamPortalEnabled } from "./portal";
import type { LoginForm } from "./useStandaloneSignIn";
import astribotDark from "./assets/astribot-logo-dark.png";
import astribotLight from "./assets/astribot-logo-light.png";

export function IAMPortalSession({ zh, onRetry }: { zh: boolean; onRetry: () => void }) {
  return (
    <div className="iam-state iam-portal-state" role="alert">
      <p>{text(zh, "sessionUnconfirmed")}</p>
      <button type="button" onClick={onRetry}>{text(zh, "retry")}</button>
      <a href={withWebBase("/login")}>{text(zh, "openUnifiedSignIn")}</a>
    </div>
  );
}

function IAMDemoAccounts({
  zh, accounts, onFill,
}: {
  zh: boolean; accounts: DemoAccount[]; onFill: (name: string, password: string) => void;
}) {
  return (
    <div className="iam-demo-accounts">
      <div className="iam-demo-title">
        <h3>{text(zh, "defaultAccounts")}</h3>
        <span className="iam-demo-badge">{text(zh, "demoBadge")}</span>
      </div>
      {accounts.map((account) => (
        <div className="iam-demo-row" key={account.username}>
          <code><span>{account.badge}</span>{account.username} / {account.password}</code>
          <button type="button" onClick={() => onFill(account.username, account.password)}>
            {text(zh, account.role === "admin" ? "fillAdmin" : "fillUser")}
          </button>
        </div>
      ))}
      <p className="iam-warning" role="note"><LockKeyhole size={15} />{text(zh, "weakPassword")}</p>
    </div>
  );
}

function IAMBrandPanel({ zh, mock }: { zh: boolean; mock: boolean }) {
  return (
    <div className="iam-login-brand-panel">
      <div className="iam-brand-top">
        <div className="iam-login-brand">
          <img src={astribotLight} alt="Astribot" />
          <img src={zh ? "/rlark-logo-zh-light.png" : "/rlark-logo-en-light.png"} alt="RLark" />
        </div>
        {mock && <span className="iam-mock-badge"><i />{text(zh, "mockBadge")}</span>}
      </div>
      <div className="iam-brand-foot">
        <div className="iam-brand-links">
          <a href="https://www.astribot.com/">{text(zh, "astribotWebsite")} ↗</a>
          <a href="https://github.com/RLinf/RLark">{text(zh, "rlarkOnGithub")} ↗</a>
        </div>
      </div>
    </div>
  );
}

function IAMLoginForm({ zh, login }: { zh: boolean; login: LoginForm }) {
  const [showPassword, setShowPassword] = useState(false);
  return (
    <form id="login-form" className="iam-form" onSubmit={(event) => void login.signIn(event)}>
      <label className="iam-field">
        <span>{text(zh, "username")}</span>
        <span className="iam-login-input">
          <UserRound size={17} />
          <input autoComplete="username" value={login.name} onChange={(e) => login.setName(e.target.value)} />
        </span>
      </label>
      <label className="iam-field">
        <span>{text(zh, "password")}</span>
        <span className="iam-login-input">
          <LockKeyhole size={17} />
          <input
            type={showPassword ? "text" : "password"}
            autoComplete="current-password"
            value={login.password}
            onChange={(e) => login.setPassword(e.target.value)}
          />
          <button
            type="button"
            className="iam-visibility-button"
            aria-label={text(zh, showPassword ? "hidePassword" : "showPassword")}
            onClick={() => setShowPassword((value) => !value)}
          >
            {showPassword ? <EyeOff size={17} /> : <Eye size={17} />}
          </button>
        </span>
      </label>
      {login.error && <p className="iam-error iam-login-error" role="alert">{login.error}</p>}
      <button className="iam-primary iam-login-submit" type="submit" disabled={login.loading}>
        {login.loading ? (
          <><span className="iam-spinner" />{text(zh, "loggingIn")}</>
        ) : (
          <>{text(zh, "login")}<span aria-hidden="true">↗</span></>
        )}
      </button>
    </form>
  );
}

export function IAMLogin({ zh, login, onRetry }: { zh: boolean; login: LoginForm; onRetry: () => void }) {
  const [demoAccounts, setDemoAccounts] = useState<DemoAccount[]>([]);
  useEffect(() => {
    void loadDemoAccounts().then(setDemoAccounts);
  }, []);
  // The published console signs in at /login; this form belongs to standalone/dev builds.
  if (iamPortalEnabled()) return <IAMPortalSession zh={zh} onRetry={onRetry} />;
  const mock = demoAccounts.length > 0;
  const fill = (name: string, password: string) => {
    login.setName(name);
    login.setPassword(password);
  };
  return (
    <section className="iam-login-screen" aria-label={text(zh, "loginTitle")}>
      <IAMBrandPanel zh={zh} mock={mock} />
      <div className="iam-login-form-panel">
        <div className="iam-login-card">
          <div className="iam-login-heading">
            <span className="iam-eyebrow">{text(zh, "signInEyebrow")}</span>
            <h2>{text(zh, "loginTitle")}</h2>
            <p>{text(zh, "loginHelp")}</p>
          </div>
          <IAMLoginForm zh={zh} login={login} />
          {mock && <IAMDemoAccounts zh={zh} accounts={demoAccounts} onFill={fill} />}
          <div className="iam-form-cobrand">
            <img src={astribotLight} alt="Astribot" className="iam-cobrand-light" />
            <img src={astribotDark} alt="Astribot" className="iam-cobrand-dark" />
            <span>for RLark</span>
          </div>
        </div>
      </div>
    </section>
  );
}
