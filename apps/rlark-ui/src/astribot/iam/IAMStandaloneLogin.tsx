import { useEffect, useState } from "react";
import { Eye, EyeOff, LockKeyhole, UserRound } from "lucide-react";
import { astriGuardLogos } from "../consoleBrand";
import { withWebBase } from "../lib/webBase";
import { iamText as text } from "./i18n";
import { loadDemoAccounts, type DemoAccount } from "./demoAccounts";
import { useLoginForm, type LoginForm, type PageSignIn } from "./useLoginForm";
import astribotDark from "./assets/astribot-logo-dark.png";
import astribotLight from "./assets/astribot-logo-light.png";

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
  const logos = astriGuardLogos();
  return (
    <div className="iam-login-brand-panel">
      <div className="iam-brand-top">
        <div className="iam-login-brand">
          <img src={withWebBase(logos.lightLogo)} alt="AstriGuard" className="iam-logo-light" />
          <img src={withWebBase(logos.darkLogo)} alt="AstriGuard" className="iam-logo-dark" />
        </div>
        {mock && <span className="iam-mock-badge"><i />{text(zh, "mockBadge")}</span>}
      </div>
      <div className="iam-brand-copy">
        <h3>{zh ? "身份与权限控制面" : "Identity & Access Control"}</h3>
        <p>
          {zh
            ? "集中管理 AstriGuard 账号、角色矩阵、会话与操作审计。"
            : "Manage AstriGuard accounts, role permissions, sessions, and audit logs."}
        </p>
        <div className="iam-brand-tags">
          <span>AstriGuard</span>
          <span>{zh ? "AstriLoop 互通" : "AstriLoop SSO"}</span>
        </div>
      </div>
      <div className="iam-brand-foot">
        <div className="iam-brand-links">
          <a href="https://www.astribot.com/" target="_blank" rel="noreferrer">{text(zh, "astribotWebsite")} ↗</a>
          <a href="https://github.com/RLinf/RLark" target="_blank" rel="noreferrer">{text(zh, "rlarkOnGithub")} ↗</a>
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

// The sign-in form of a console without the portal: the dev server's and the mock console's.
export default function IAMStandaloneLogin({ zh, signIn }: { zh: boolean; signIn: PageSignIn }) {
  const login = useLoginForm(zh, signIn);
  const [demoAccounts, setDemoAccounts] = useState<DemoAccount[]>([]);
  useEffect(() => {
    void loadDemoAccounts().then(setDemoAccounts);
  }, []);
  const mock = demoAccounts.length > 0;
  const fill = (name: string, password: string) => {
    login.setName(name);
    login.setPassword(password);
  };
  return (
    <div className="iam-login-frame">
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
              <img src={astribotLight} alt="Astribot" className="iam-logo-light" />
              <img src={astribotDark} alt="Astribot" className="iam-logo-dark" />
              <span>· Powered by RLark Open Source</span>
            </div>
          </div>
        </div>
      </section>
    </div>
  );
}
