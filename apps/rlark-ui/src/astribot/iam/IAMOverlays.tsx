import { useRef, type FormEvent } from "react";
import { X } from "lucide-react";
import { iamText as text, type IAMMessage } from "./i18n";
import type { AuditEvent, IAMRole, IAMSessionView, IAMUser } from "./api";
import { dateLabel, eventLabel, initials, useModalKeyboard } from "./parts";
import { trapFocus } from "../components/dialogKeyboard";
import { userActions } from "./IAMUsers";
import type { DialogKind, IamOverlays, UserForm } from "./useIamOverlays";

const dialogLabels: Record<DialogKind, IAMMessage> = {
  create: "createUser",
  edit: "edit",
  reset: "reset",
  disable: "disable",
  enable: "enable",
  delete: "delete",
};
const confirmationCopy: Record<"disable" | "enable" | "delete", IAMMessage> = {
  disable: "disablePrompt",
  enable: "enablePrompt",
  delete: "deletePrompt",
};

function IAMSessionList({ zh, sessions }: { zh: boolean; sessions: IAMSessionView[] }) {
  return (
    <section className="iam-drawer-section">
      <div className="iam-session-heading">
        <h3>{text(zh, "sessionList")}</h3>
        <span>{sessions.filter((s) => !s.revokedAt).length} {text(zh, "activeSession")}</span>
      </div>
      <div className="iam-session-list">
        {sessions.length === 0 && <p>{text(zh, "noSessions")}</p>}
        {sessions.map((s) => (
          <div className="iam-session-row" key={s.id}>
            <span className={`iam-session-dot ${s.revokedAt ? "is-revoked" : ""}`} />
            <span>
              <strong>{s.userAgent || text(zh, "consoleSession")}</strong>
              <small>{dateLabel(s.lastSeenAt, zh)} · {s.ip}</small>
            </span>
            <em>{text(zh, s.revokedAt ? "revokedSession" : "activeSession")}</em>
          </div>
        ))}
      </div>
    </section>
  );
}

function IAMAccountFacts({ zh, user }: { zh: boolean; user: IAMUser }) {
  const role = <span className={`iam-pill ${user.role === "admin" ? "is-admin" : ""}`}>{text(zh, user.role)}</span>;
  return (
    <section className="iam-drawer-section">
      <h3>{text(zh, "accountFacts")}</h3>
      <dl className="iam-facts">
        <div><dt>{text(zh, "role")}</dt><dd>{role}</dd></div>
        <div><dt>{text(zh, "status")}</dt><dd>{text(zh, user.status)}</dd></div>
        <div><dt>{text(zh, "created")}</dt><dd>{dateLabel(user.createdAt, zh)}</dd></div>
        <div><dt>{text(zh, "lastLogin")}</dt><dd>{dateLabel(user.lastLoginAt, zh)}</dd></div>
      </dl>
    </section>
  );
}

function IAMDrawerUser({ zh, user, sessions, currentUserId, onAction }: {
  zh: boolean;
  user: IAMUser;
  sessions: IAMSessionView[];
  currentUserId: string | null;
  onAction: (kind: DialogKind, user: IAMUser, trigger: HTMLElement) => void;
}) {
  const self = user.id === currentUserId;
  return (
    <>
      <div className="iam-drawer-person">
        <span className="iam-avatar is-large">{initials(user.displayName || user.username)}</span>
        <div><strong>{user.displayName}</strong><span>@{user.username}</span></div>
        <span className={`iam-status ${user.status}`}><i />{text(zh, user.status)}</span>
      </div>
      <IAMAccountFacts zh={zh} user={user} />
      {/* The server lists the caller's own sessions only. */}
      {self && <IAMSessionList zh={zh} sessions={sessions} />}
      <div className="iam-drawer-actions">
        {self && <span className="iam-self-pill">{text(zh, "you")}</span>}
        {!self && userActions(user).map(({ kind, label }) => (
          <button
            key={kind}
            type="button"
            className={kind === "delete" ? "iam-danger" : undefined}
            onClick={(event) => onAction(kind, user, event.currentTarget)}
          >
            {text(zh, label)}
          </button>
        ))}
      </div>
    </>
  );
}

function IAMDrawerEvent({ zh, event }: { zh: boolean; event: AuditEvent }) {
  return (
    <>
      <div className="iam-event-summary">
        <span className={`iam-pill ${event.result === "success" ? "is-active" : "is-disabled"}`}>
          {text(zh, event.result)}
        </span>
        <strong>{eventLabel(zh, event.action)}</strong>
        <small>{dateLabel(event.time, zh)}</small>
      </div>
      <section className="iam-drawer-section">
        <h3>{text(zh, "eventDetails")}</h3>
        <dl className="iam-facts">
          <div>
            <dt>{text(zh, "actor")}</dt>
            <dd>
              <span className="iam-actor-cell">
                <span className="iam-avatar is-small">{initials(event.actor)}</span>
                {event.actor}
              </span>
            </dd>
          </div>
          <div>
            <dt>{text(zh, "target")}</dt>
            <dd>{event.target}</dd>
          </div>
          <div>
            <dt>{text(zh, "action")}</dt>
            <dd>{eventLabel(zh, event.action)}</dd>
          </div>
          <div>
            <dt>{text(zh, "time")}</dt>
            <dd>{dateLabel(event.time, zh)}</dd>
          </div>
          <div>
            <dt>{text(zh, "ip")}</dt>
            <dd>
              <code>{event.ip}</code>
            </dd>
          </div>
          <div>
            <dt>ID</dt>
            <dd>
              <code>{event.id}</code>
            </dd>
          </div>
        </dl>
      </section>
      <section className="iam-drawer-section">
        <h3>{text(zh, "eventDrawerHint")}</h3>
        <p>{event.detail}</p>
      </section>
    </>
  );
}

export function IAMDrawer({
  zh,
  drawerUser,
  drawerEvent,
  sessions,
  currentUserId,
  covered,
  onClose,
  onAction,
}: {
  zh: boolean;
  drawerUser: IAMUser | null;
  drawerEvent: AuditEvent | null;
  sessions: IAMSessionView[];
  currentUserId: string | null;
  covered: boolean;
  onClose: () => void;
  onAction: (kind: DialogKind, user: IAMUser, trigger: HTMLElement) => void;
}) {
  const drawerRef = useRef<HTMLDivElement>(null);
  // Under a dialog the drawer leaves the keyboard to it, so one Escape closes only the dialog.
  const shown = drawerUser ? `user:${drawerUser.id}` : drawerEvent && `event:${drawerEvent.id}`;
  useModalKeyboard(drawerRef, covered ? null : shown, onClose);
  if (!drawerUser && !drawerEvent) return null;
  return (
    <div
      className="iam-drawer-backdrop"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <aside className="iam-drawer" ref={drawerRef} onKeyDown={trapFocus} role="dialog" aria-modal="true" aria-labelledby="iam-drawer-title">
        <div className="iam-drawer-head">
          <div>
            <span className="iam-eyebrow">{text(zh, drawerUser ? "accountInfo" : "eventDetails")}</span>
            <h2 id="iam-drawer-title">{text(zh, drawerUser ? "userDetails" : "eventDetails")}</h2>
          </div>
          <button className="iam-icon-button" type="button" aria-label={text(zh, "close")} onClick={onClose}>
            <X size={18} />
          </button>
        </div>
        {drawerUser && (
          <IAMDrawerUser
            zh={zh}
            user={drawerUser}
            sessions={sessions}
            currentUserId={currentUserId}
            onAction={onAction}
          />
        )}
        {drawerEvent && <IAMDrawerEvent zh={zh} event={drawerEvent} />}
      </aside>
    </div>
  );
}

function IAMUserForm({
  zh,
  editing,
  form,
  setForm,
  roleOrder,
  stationOperatorEnabled,
  error,
  busy,
  onSubmit,
  onClose,
}: {
  zh: boolean;
  editing: boolean;
  form: UserForm;
  setForm: (form: UserForm) => void;
  roleOrder: IAMRole[];
  stationOperatorEnabled: boolean;
  error: string;
  busy: boolean;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
  onClose: () => void;
}) {
  return (
    <form className="iam-form" onSubmit={onSubmit}>
      <label className="iam-field">
        <span>{text(zh, "username")}</span>
        <input
          autoComplete="username"
          value={form.username}
          readOnly={editing}
          onChange={(e) => setForm({ ...form, username: e.target.value })}
        />
      </label>
      <label className="iam-field">
        <span>{text(zh, "displayName")}</span>
        <input value={form.displayName} onChange={(e) => setForm({ ...form, displayName: e.target.value })} />
      </label>
      <label className="iam-field">
        <span>{text(zh, "role")}</span>
        <select value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value as IAMRole })}>
          {form.role === "robot-operator" && !stationOperatorEnabled && (
            <option value="robot-operator">{text(zh, form.role)}</option>
          )}
          {roleOrder.map((entry) => (
            <option key={entry} value={entry}>
              {text(zh, entry)}
            </option>
          ))}
        </select>
      </label>
      {!editing && (
        <label className="iam-field">
          <span>{text(zh, "initialPassword")}</span>
          <input
            type="password"
            autoComplete="new-password"
            value={form.password}
            onChange={(e) => setForm({ ...form, password: e.target.value })}
          />
        </label>
      )}
      {error && (
        <p className="iam-error" role="alert">
          {error}
        </p>
      )}
      <div className="iam-modal-actions">
        <button className="iam-primary" type="submit" disabled={busy}>
          {text(zh, editing ? "save" : "createUser")}
        </button>
        <button type="button" onClick={onClose}>
          {text(zh, "cancel")}
        </button>
      </div>
    </form>
  );
}

function IAMResetForm({
  zh,
  overlays,
  busy,
  onSubmit,
}: {
  zh: boolean;
  overlays: IamOverlays;
  busy: boolean;
  onSubmit: () => void;
}) {
  const passwordField = (
    label: "newPassword" | "confirmPassword",
    value: string,
    setValue: (value: string) => void,
  ) => (
    <label className="iam-field">
      <span>{text(zh, label)}</span>
      <input type="password" autoComplete="new-password" value={value} onChange={(e) => setValue(e.target.value)} />
    </label>
  );
  return (
    <form
      className="iam-form"
      onSubmit={(e) => {
        e.preventDefault();
        onSubmit();
      }}
    >
      <p>{text(zh, "resetPrompt")}</p>
      {passwordField("newPassword", overlays.newPassword, overlays.setNewPassword)}
      {passwordField("confirmPassword", overlays.confirmPassword, overlays.setConfirmPassword)}
      {overlays.modalError && (
        <p className="iam-error" role="alert">
          {overlays.modalError}
        </p>
      )}
      <div className="iam-modal-actions">
        <button className="iam-primary" type="submit" disabled={busy}>
          {text(zh, "reset")}
        </button>
        <button type="button" onClick={overlays.closeDialog}>
          {text(zh, "cancel")}
        </button>
      </div>
    </form>
  );
}

function IAMConfirmation({
  zh,
  kind,
  user,
  error,
  busy,
  onConfirm,
  onClose,
}: {
  zh: boolean;
  kind: keyof typeof confirmationCopy;
  user: IAMUser;
  error: string;
  busy: boolean;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const question = text(zh, confirmationCopy[kind]);
  return (
    <div className="iam-form">
      <p>{kind === "delete" ? `${user.username} · ${question}` : question}</p>
      {error && (
        <p className="iam-error" role="alert">
          {error}
        </p>
      )}
      <div className="iam-modal-actions">
        <button
          className={kind === "delete" ? "iam-danger" : "iam-primary"}
          type="button"
          disabled={busy}
          onClick={onConfirm}
        >
          {text(zh, dialogLabels[kind])}
        </button>
        <button type="button" onClick={onClose}>
          {text(zh, "cancel")}
        </button>
      </div>
    </div>
  );
}

export function IAMDialog({
  zh,
  overlays,
  targetUser,
  roleOrder,
  stationOperatorEnabled,
  busy,
  onSaveUser,
  onConfirmAction,
}: {
  zh: boolean;
  overlays: IamOverlays;
  targetUser: IAMUser | null;
  roleOrder: IAMRole[];
  stationOperatorEnabled: boolean;
  busy: boolean;
  onSaveUser: (event: FormEvent<HTMLFormElement>) => void;
  onConfirmAction: () => void;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);
  const { dialog, modalError, closeDialog } = overlays;
  useModalKeyboard(dialogRef, dialog, closeDialog);
  // The account may have gone with the last reload of the list.
  if (!dialog || (dialog.kind !== "create" && !targetUser)) return null;

  const body = () => {
    if (dialog.kind === "create" || dialog.kind === "edit")
      return (
        <IAMUserForm
          zh={zh}
          editing={dialog.kind === "edit"}
          form={overlays.form}
          setForm={overlays.setForm}
          roleOrder={roleOrder}
          stationOperatorEnabled={stationOperatorEnabled}
          error={modalError}
          busy={busy}
          onSubmit={onSaveUser}
          onClose={closeDialog}
        />
      );
    if (dialog.kind === "reset")
      return <IAMResetForm zh={zh} overlays={overlays} busy={busy} onSubmit={onConfirmAction} />;
    return (
      <IAMConfirmation
        zh={zh}
        kind={dialog.kind}
        user={targetUser!}
        error={modalError}
        busy={busy}
        onConfirm={onConfirmAction}
        onClose={closeDialog}
      />
    );
  };
  return (
    <div
      className="iam-modal-backdrop"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) closeDialog();
      }}
    >
      <div className="iam-modal" ref={dialogRef} onKeyDown={trapFocus} role="dialog" aria-modal="true" aria-labelledby="iam-dialog-title">
        <div className="iam-modal-heading">
          <h2 id="iam-dialog-title">{text(zh, dialogLabels[dialog.kind])}</h2>
          <button type="button" className="iam-icon-button" aria-label={text(zh, "close")} onClick={closeDialog}>
            <X size={18} />
          </button>
        </div>
        {body()}
      </div>
    </div>
  );
}
