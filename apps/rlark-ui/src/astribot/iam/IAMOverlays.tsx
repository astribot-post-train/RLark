import { useRef, type FormEvent } from "react";
import { X } from "lucide-react";
import { iamRoleText, iamText as text, type IAMMessage } from "./i18n";
import type { AuditEvent, IAMRole, IAMSessionView, IAMUser } from "./api";
import { dateLabel, eventLabel, initials, useModalKeyboard } from "./parts";
import { trapFocus } from "../components/dialogKeyboard";
import { userActions, type UserAction } from "./IAMUsers";

export type DialogKind = "create" | UserAction;
export type DialogState = { kind: DialogKind; userId?: string } | null;
export type UserForm = { username: string; displayName: string; role: IAMRole; password: string };

const dialogLabels: Record<DialogKind, IAMMessage> = {
  create: "createUser", edit: "edit", reset: "reset", disable: "disable", enable: "enable", delete: "delete",
};
const confirmationCopy: Record<"disable" | "enable" | "delete", IAMMessage> = {
  disable: "disablePrompt", enable: "enablePrompt", delete: "deletePrompt",
};

function IAMDrawerUser({ zh, user, sessions, currentUserId, onAction }: {
  zh: boolean; user: IAMUser; sessions: IAMSessionView[]; currentUserId: string | null;
  onAction: (kind: DialogKind, user: IAMUser, trigger: HTMLElement) => void;
}) {
  return (
    <>
      <div className="iam-drawer-person">
        <span className="iam-avatar is-large">{initials(user.displayName || user.username)}</span>
        <div><strong>{user.displayName}</strong><span>@{user.username}</span></div>
        <span className={`iam-status ${user.status}`}><i />{text(zh, user.status)}</span>
      </div>
      <section className="iam-drawer-section">
        <h3>{text(zh, "accountFacts")}</h3>
        <dl className="iam-facts">
          <div><dt>{text(zh, "role")}</dt><dd><span className={`iam-pill ${user.role === "admin" ? "is-admin" : ""}`}>{iamRoleText(zh, user.role)}</span></dd></div>
          <div><dt>{text(zh, "status")}</dt><dd>{text(zh, user.status)}</dd></div>
          <div><dt>{text(zh, "created")}</dt><dd>{dateLabel(user.createdAt, zh)}</dd></div>
          <div><dt>{text(zh, "lastLogin")}</dt><dd>{dateLabel(user.lastLoginAt, zh)}</dd></div>
        </dl>
      </section>
      {/* The server lists the caller's own sessions only. */}
      {user.id === currentUserId && (
        <section className="iam-drawer-section">
          <div className="iam-session-heading">
            <h3>{text(zh, "sessionList")}</h3>
            <span>{sessions.filter((s) => !s.revokedAt).length} {text(zh, "activeSession")}</span>
          </div>
          <div className="iam-session-list">
            {sessions.length === 0 ? <p>{text(zh, "noSessions")}</p> : sessions.map((s) => (
              <div className="iam-session-row" key={s.id}>
                <span className={`iam-session-dot ${s.revokedAt ? "is-revoked" : ""}`} />
                <span>
                  <strong>{s.userAgent || text(zh, "consoleSession")}</strong>
                  <small>{dateLabel(s.lastSeenAt ?? s.createdAt, zh)} · {s.ip ?? "—"}</small>
                </span>
                <em>{text(zh, s.revokedAt ? "revokedSession" : "activeSession")}</em>
              </div>
            ))}
          </div>
        </section>
      )}
      <div className="iam-drawer-actions">
        {user.id === currentUserId ? (
          <span className="iam-self-pill">{text(zh, "you")}</span>
        ) : (
          userActions(user).map(({ kind, label }) => (
            <button key={kind} type="button" className={kind === "delete" ? "iam-danger" : undefined} onClick={(e) => onAction(kind, user, e.currentTarget)}>
              {text(zh, label)}
            </button>
          ))
        )}
      </div>
    </>
  );
}

function IAMDrawerEvent({ zh, event }: { zh: boolean; event: AuditEvent }) {
  return (
    <>
      <div className="iam-event-summary">
        <span className={`iam-pill ${event.result === "success" ? "is-active" : "is-disabled"}`}>{text(zh, event.result)}</span>
        <strong>{eventLabel(zh, event.action)}</strong>
        <small>{dateLabel(event.time, zh)}</small>
      </div>
      <section className="iam-drawer-section">
        <h3>{text(zh, "eventDetails")}</h3>
        <dl className="iam-facts">
          <div><dt>{text(zh, "actor")}</dt><dd><span className="iam-actor-cell"><span className="iam-avatar is-small">{initials(event.actor)}</span>{event.actor}</span></dd></div>
          <div><dt>{text(zh, "target")}</dt><dd>{event.target}</dd></div>
          <div><dt>{text(zh, "action")}</dt><dd>{eventLabel(zh, event.action)}</dd></div>
          <div><dt>{text(zh, "time")}</dt><dd>{dateLabel(event.time, zh)}</dd></div>
          <div><dt>{text(zh, "ip")}</dt><dd><code>{event.ip}</code></dd></div>
          <div><dt>ID</dt><dd><code>{event.id}</code></dd></div>
        </dl>
      </section>
      <section className="iam-drawer-section">
        <h3>{text(zh, "eventDrawerHint")}</h3>
        <p>{event.detail}</p>
      </section>
    </>
  );
}

export function IAMDrawer({ zh, drawerUser, drawerEvent, sessions, currentUserId, covered, onClose, onAction }: {
  zh: boolean; drawerUser: IAMUser | null; drawerEvent: AuditEvent | null;
  sessions: IAMSessionView[]; currentUserId: string | null; covered: boolean; onClose: () => void;
  onAction: (kind: DialogKind, user: IAMUser, trigger: HTMLElement) => void;
}) {
  const drawerRef = useRef<HTMLDivElement>(null);
  // Under a dialog the drawer leaves the keyboard to it, so one Escape closes only the dialog.
  useModalKeyboard(drawerRef, covered ? null : drawerUser ? `user:${drawerUser.id}` : drawerEvent ? `event:${drawerEvent.id}` : null, onClose);
  if (!drawerUser && !drawerEvent) return null;
  return (
    <div className="iam-drawer-backdrop" onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      <aside className="iam-drawer" ref={drawerRef} onKeyDown={trapFocus} role="dialog" aria-modal="true" aria-labelledby="iam-drawer-title">
        <div className="iam-drawer-head">
          <div>
            <span className="iam-eyebrow">{text(zh, drawerUser ? "accountInfo" : "eventDetails")}</span>
            <h2 id="iam-drawer-title">{text(zh, drawerUser ? "userDetails" : "eventDetails")}</h2>
          </div>
          <button className="iam-icon-button" type="button" aria-label={text(zh, "close")} onClick={onClose}><X size={18} /></button>
        </div>
        {drawerUser && <IAMDrawerUser zh={zh} user={drawerUser} sessions={sessions} currentUserId={currentUserId} onAction={onAction} />}
        {drawerEvent && <IAMDrawerEvent zh={zh} event={drawerEvent} />}
      </aside>
    </div>
  );
}

function IAMUserForm({ zh, editing, form, setForm, roleOrder, stationOperatorEnabled, error, busy, onSubmit, onClose }: {
  zh: boolean; editing: boolean; form: UserForm; setForm: (form: UserForm) => void; roleOrder: IAMRole[];
  stationOperatorEnabled: boolean; error: string; busy: boolean; onSubmit: (event: FormEvent<HTMLFormElement>) => void; onClose: () => void;
}) {
  return (
    <form className="iam-form" onSubmit={onSubmit}>
      <label className="iam-field">
        <span>{text(zh, "username")}</span>
        <input autoComplete="username" value={form.username} readOnly={editing} onChange={(e) => setForm({ ...form, username: e.target.value })} />
      </label>
      <label className="iam-field">
        <span>{text(zh, "displayName")}</span>
        <input value={form.displayName} onChange={(e) => setForm({ ...form, displayName: e.target.value })} />
      </label>
      <label className="iam-field">
        <span>{text(zh, "role")}</span>
        <select value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value as IAMRole })}>
          {form.role === "robot-operator" && !stationOperatorEnabled && <option value="robot-operator">{iamRoleText(zh, form.role)}</option>}
          {roleOrder.map((entry) => <option key={entry} value={entry}>{iamRoleText(zh, entry)}</option>)}
        </select>
      </label>
      {!editing && (
        <label className="iam-field">
          <span>{text(zh, "initialPassword")}</span>
          <input type="password" autoComplete="new-password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} />
        </label>
      )}
      {error && <p className="iam-error" role="alert">{error}</p>}
      <div className="iam-modal-actions">
        <button className="iam-primary" type="submit" disabled={busy}>{text(zh, editing ? "save" : "createUser")}</button>
        <button type="button" onClick={onClose}>{text(zh, "cancel")}</button>
      </div>
    </form>
  );
}

export function IAMDialog({
  zh, dialog, targetUser, roleOrder, stationOperatorEnabled, form, setForm,
  newPassword, setNewPassword, confirmPassword, setConfirmPassword, modalError, busy, onSaveUser, onConfirmAction, onClose,
}: {
  zh: boolean; dialog: DialogState; targetUser: IAMUser | null; roleOrder: IAMRole[]; stationOperatorEnabled: boolean;
  form: UserForm; setForm: (form: UserForm) => void; newPassword: string; setNewPassword: (value: string) => void;
  confirmPassword: string; setConfirmPassword: (value: string) => void; modalError: string; busy: boolean;
  onSaveUser: (event: FormEvent<HTMLFormElement>) => void; onConfirmAction: () => void; onClose: () => void;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);
  useModalKeyboard(dialogRef, dialog, onClose);
  if (!dialog || (dialog.kind !== "create" && !targetUser)) return null;
  const editing = dialog.kind === "edit";
  const isForm = dialog.kind === "create" || editing;
  const isReset = dialog.kind === "reset";
  const confirmMessage = dialog.kind === "delete"
    ? `${targetUser!.username} · ${text(zh, "deletePrompt")}`
    : dialog.kind === "disable" || dialog.kind === "enable" ? text(zh, confirmationCopy[dialog.kind]) : "";
  const error = modalError && <p className="iam-error" role="alert">{modalError}</p>;
  const cancel = <button type="button" onClick={onClose}>{text(zh, "cancel")}</button>;
  return (
    <div className="iam-modal-backdrop" onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      <div className="iam-modal" ref={dialogRef} onKeyDown={trapFocus} role="dialog" aria-modal="true" aria-labelledby="iam-dialog-title">
        <div className="iam-modal-heading">
          <h2 id="iam-dialog-title">{text(zh, dialogLabels[dialog.kind])}</h2>
          <button type="button" className="iam-icon-button" aria-label={text(zh, "close")} onClick={onClose}><X size={18} /></button>
        </div>
        {isForm && (
          <IAMUserForm
            zh={zh} editing={editing} form={form} setForm={setForm} roleOrder={roleOrder}
            stationOperatorEnabled={stationOperatorEnabled} error={modalError} busy={busy} onSubmit={onSaveUser} onClose={onClose}
          />
        )}
        {isReset && (
          <form className="iam-form" onSubmit={(e) => { e.preventDefault(); onConfirmAction(); }}>
            <p>{text(zh, "resetPrompt")}</p>
            <label className="iam-field"><span>{text(zh, "newPassword")}</span><input type="password" autoComplete="new-password" value={newPassword} onChange={(e) => setNewPassword(e.target.value)} /></label>
            <label className="iam-field"><span>{text(zh, "confirmPassword")}</span><input type="password" autoComplete="new-password" value={confirmPassword} onChange={(e) => setConfirmPassword(e.target.value)} /></label>
            {error}
            <div className="iam-modal-actions">
              <button className="iam-primary" type="submit" disabled={busy}>{text(zh, "reset")}</button>
              {cancel}
            </div>
          </form>
        )}
        {!isForm && !isReset && (
          <div className="iam-form">
            <p>{confirmMessage}</p>
            {error}
            <div className="iam-modal-actions">
              <button className={dialog.kind === "delete" ? "iam-danger" : "iam-primary"} type="button" disabled={busy} onClick={onConfirmAction}>
                {text(zh, dialogLabels[dialog.kind])}
              </button>
              {cancel}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
