import { useState, type FormEvent } from "react";
import { Check, KeyRound, ShieldCheck } from "lucide-react";
import { iamRoleText, iamText as text } from "./i18n";
import type { AuditEvent, IAMSessionView, IAMUser } from "./api";
import { dateLabel, eventLabels, initials } from "./parts";

export type PasswordChange = { current: string; next: string; confirm: string };

function ProfileHero({ zh, user, activeCount }: { zh: boolean; user: IAMUser; activeCount: number }) {
  return (
    <section className="iam-profile-hero" aria-label={text(zh, "accountInfo")}>
      <div className="iam-profile-hero-main">
        <span className="iam-profile-hero-avatar" aria-hidden="true">
          {initials(user.displayName || user.username)}
        </span>
        <div className="iam-profile-hero-copy">
          <h2>{user.displayName}</h2>
          <span className="iam-profile-username">@{user.username}</span>
          <div className="iam-profile-badges">
            <span className={`iam-profile-role ${user.role}`}>{iamRoleText(zh, user.role)}</span>
            <span className={`iam-profile-status ${user.status}`}><i />{text(zh, user.status)}</span>
          </div>
        </div>
      </div>
      <dl className="iam-profile-hero-facts">
        <div><dt>{text(zh, "created")}</dt><dd>{dateLabel(user.createdAt, zh)}</dd></div>
        <div><dt>{text(zh, "lastLogin")}</dt><dd>{dateLabel(user.lastLoginAt, zh)}</dd></div>
        <div><dt>{text(zh, "activeSessionCount")}</dt><dd className="iam-profile-fact-number">{activeCount}</dd></div>
        <div>
          <dt>{text(zh, "status")}</dt>
          <dd><span className={`iam-profile-status ${user.status}`}><i />{text(zh, user.status)}</span></dd>
        </div>
      </dl>
    </section>
  );
}

function PasswordCard({
  zh, busy, onChangePassword,
}: {
  zh: boolean; busy: boolean;
  onChangePassword: (change: PasswordChange) => Promise<string>;
}) {
  const [change, setChange] = useState<PasswordChange>({ current: "", next: "", confirm: "" });
  const [error, setError] = useState("");
  const [showPasswords, setShowPasswords] = useState(false);

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setError("");
    const message = await onChangePassword(change);
    setError(message);
    if (!message) setChange({ current: "", next: "", confirm: "" });
  };

  const passwordField = (key: keyof PasswordChange, label: "currentPassword" | "newPassword" | "confirmPassword") => (
    <label className="iam-field">
      <span>{text(zh, label)}</span>
      <input
        type={showPasswords ? "text" : "password"}
        autoComplete={key === "current" ? "current-password" : "new-password"}
        value={change[key]}
        onChange={(event) => setChange({ ...change, [key]: event.target.value })}
      />
    </label>
  );

  return (
    <section className="iam-panel iam-profile-card iam-password-card">
      <div className="iam-card-heading">
        <span className="iam-card-icon"><KeyRound size={18} /></span>
        <div>
          <h2>{text(zh, "changePassword")}</h2>
          <p>{text(zh, "passwordStrength")}</p>
        </div>
      </div>
      <form className="iam-form iam-password-form" onSubmit={submit}>
        {passwordField("current", "currentPassword")}
        <div className="iam-password-pair">
          {passwordField("next", "newPassword")}
          {passwordField("confirm", "confirmPassword")}
        </div>
        <ul className="iam-password-rules" aria-label={text(zh, "passwordRules")}>
          <li className={change.next.length >= 8 ? "is-met" : ""}><Check size={14} />{text(zh, "ruleLength")}</li>
          <li className={change.confirm && change.next === change.confirm ? "is-met" : ""}><Check size={14} />{text(zh, "ruleMatch")}</li>
          <li className={change.next && change.next !== change.current ? "is-met" : ""}><Check size={14} />{text(zh, "ruleDifferent")}</li>
        </ul>
        <label className="iam-check">
          <input type="checkbox" checked={showPasswords} onChange={(event) => setShowPasswords(event.target.checked)} />
          {text(zh, "showPasswords")}
        </label>
        {error && <p className="iam-error" role="alert">{error}</p>}
        <button className="iam-primary iam-profile-save" type="submit" disabled={busy}>
          {text(zh, "changePassword")}
        </button>
      </form>
    </section>
  );
}

function SessionsCard({
  zh, user, sessions, currentSessionId, activeCount, busy, onRevokeOthers,
}: {
  zh: boolean; user: IAMUser; sessions: IAMSessionView[];
  currentSessionId: string | null; activeCount: number; busy: boolean; onRevokeOthers: () => void;
}) {
  return (
    <section className="iam-panel iam-profile-card iam-security-card">
      <div className="iam-card-heading">
        <span className="iam-card-icon is-success"><ShieldCheck size={18} /></span>
        <div><h2>{text(zh, "securitySessions")}</h2></div>
      </div>
      <div className="iam-security-status-row">
        <span className={`iam-profile-status ${user.status}`}>
          <i />{text(zh, user.status === "active" ? "protectedAccount" : "disabled")}
        </span>
        <span>{activeCount} {text(zh, "activeSession")}</span>
      </div>
      <div className="iam-session-heading">
        <strong>{text(zh, "sessionList")}</strong>
        <button type="button" disabled={busy || activeCount <= (currentSessionId ? 1 : 0)} onClick={onRevokeOthers}>
          {text(zh, "revokeSessions")}
        </button>
      </div>
      <div className="iam-session-list iam-profile-session-list">
        {sessions.length === 0 ? (
          <p>{text(zh, "noSessions")}</p>
        ) : (
          sessions.map((session) => {
            const current = session.id === currentSessionId;
            return (
              <div className={`iam-profile-session-row ${current ? "is-current" : ""}`} key={session.id}>
                <span className={`iam-session-dot ${session.revokedAt ? "is-revoked" : ""}`} />
                <span className="iam-profile-session-copy">
                  <strong>
                    {session.userAgent || text(zh, "browserSession")}
                    {current && <em>{text(zh, "currentSession")}</em>}
                  </strong>
                  <small>{text(zh, "lastSeen")} · {dateLabel(session.lastSeenAt ?? session.createdAt, zh)}</small>
                  <small>IP · {session.ip ?? "—"}</small>
                </span>
                <span className={`iam-session-state ${session.revokedAt ? "is-revoked" : ""}`}>
                  {text(zh, session.revokedAt ? "revokedSession" : "activeSession")}
                </span>
              </div>
            );
          })
        )}
      </div>
    </section>
  );
}

function ActivityCard({
  zh, events, onViewAudit,
}: {
  zh: boolean; events: AuditEvent[]; onViewAudit: () => void;
}) {
  return (
    <section className="iam-panel iam-profile-card iam-profile-activity" aria-labelledby="iam-profile-activity-title">
      <div className="iam-profile-activity-heading">
        <h2 id="iam-profile-activity-title">{text(zh, "recentActivity")}</h2>
        <button type="button" onClick={onViewAudit}>
          {text(zh, "viewAllAudit")}<span aria-hidden="true">↗</span>
        </button>
      </div>
      {events.length ? (
        <ul className="iam-profile-activity-list">
          {events.map((event) => (
            <li className="iam-profile-activity-row" key={event.id}>
              <span className="iam-profile-activity-action">{text(zh, eventLabels[event.action] ?? "action")}</span>
              <span className="iam-profile-activity-target">{event.target}</span>
              <time className="iam-profile-activity-time" dateTime={event.time}>{dateLabel(event.time, zh)}</time>
              <span className="iam-profile-activity-ip">{event.ip}</span>
              <span className={`iam-profile-result ${event.result}`}>{text(zh, event.result)}</span>
            </li>
          ))}
        </ul>
      ) : (
        <p className="iam-profile-activity-empty">{text(zh, "noRecentActivity")}</p>
      )}
    </section>
  );
}

// The signed-in account: its facts, password, sessions and recent activity.
export function IAMProfile({
  zh, user, sessions, currentSessionId, events, busy, onChangePassword, onRevokeOthers, onViewAudit,
}: {
  zh: boolean; user: IAMUser; sessions: IAMSessionView[]; currentSessionId: string | null;
  events: AuditEvent[]; busy: boolean;
  onChangePassword: (change: PasswordChange) => Promise<string>;
  onRevokeOthers: () => void; onViewAudit: () => void;
}) {
  const userSessions = sessions.filter((session) => session.userId === user.id);
  const activeCount = userSessions.filter((session) => !session.revokedAt).length;
  const recentEvents = events.filter((event) => event.actor === user.username || event.target === user.username).slice(0, 6);

  return (
    <div className="iam-content iam-profile-content">
      <div className="iam-page-heading">
        <div>
          <span className="iam-eyebrow">{text(zh, "businessEyebrow")}</span>
          <h1>{text(zh, "profile")}</h1>
          <p>{text(zh, "profileDescription")}</p>
        </div>
      </div>
      <ProfileHero zh={zh} user={user} activeCount={activeCount} />
      {user.role !== "admin" && <p className="iam-profile-guidance">{text(zh, "ordinaryUserNote")}</p>}
      <div className="iam-profile-settings">
        <PasswordCard zh={zh} busy={busy} onChangePassword={onChangePassword} />
        <SessionsCard
          zh={zh} user={user} sessions={userSessions} currentSessionId={currentSessionId}
          activeCount={activeCount} busy={busy} onRevokeOthers={onRevokeOthers}
        />
        <ActivityCard zh={zh} events={recentEvents} onViewAudit={onViewAudit} />
      </div>
    </div>
  );
}
