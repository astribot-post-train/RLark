import { useRef, type ReactNode } from "react";
import { X } from "lucide-react";
import { iamText as text } from "./i18n";
import type { AuditEvent, IAMSessionView, IAMUser } from "./api";
import { dateLabel, eventLabel, initials, useModalKeyboard } from "./parts";
import { trapFocus } from "../components/dialogKeyboard";
import { userActions, type OnUserAction } from "./IAMUsers";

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

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return <div><dt>{label}</dt><dd>{children}</dd></div>;
}

function IAMAccountFacts({ zh, user }: { zh: boolean; user: IAMUser }) {
  return (
    <section className="iam-drawer-section">
      <h3>{text(zh, "accountFacts")}</h3>
      <dl className="iam-facts">
        <Fact label={text(zh, "role")}>
          <span className={`iam-pill ${user.role === "admin" ? "is-admin" : ""}`}>{text(zh, user.role)}</span>
        </Fact>
        <Fact label={text(zh, "status")}>{text(zh, user.status)}</Fact>
        <Fact label={text(zh, "created")}>{dateLabel(user.createdAt, zh)}</Fact>
        <Fact label={text(zh, "lastLogin")}>{dateLabel(user.lastLoginAt, zh)}</Fact>
      </dl>
    </section>
  );
}

function IAMDrawerUser({ zh, user, sessions, currentUserId, onAction }: {
  zh: boolean;
  user: IAMUser;
  sessions: IAMSessionView[];
  currentUserId: string | null;
  onAction: OnUserAction;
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
          <Fact label={text(zh, "actor")}>
            <span className="iam-actor-cell">
              <span className="iam-avatar is-small">{initials(event.actor)}</span>
              {event.actor}
            </span>
          </Fact>
          <Fact label={text(zh, "target")}>{event.target}</Fact>
          <Fact label={text(zh, "action")}>{eventLabel(zh, event.action)}</Fact>
          <Fact label={text(zh, "time")}>{dateLabel(event.time, zh)}</Fact>
          <Fact label={text(zh, "ip")}><code>{event.ip}</code></Fact>
          <Fact label="ID"><code>{event.id}</code></Fact>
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
  onAction: OnUserAction;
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
