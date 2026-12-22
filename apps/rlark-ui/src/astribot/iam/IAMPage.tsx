import { useEffect, useState, type ReactNode } from "react";
import { iamText as text } from "./i18n";
import { standardRoles, type IAMRole, type IAMUser } from "./api";
import { iamPortalEnabled } from "./portal";
import { IAMUsers, noUserFilters, type UserFilters } from "./IAMUsers";
import { IAMRoles } from "./IAMRoles";
import { IAMAudit, noAuditFilters, type AuditFilters } from "./IAMAudit";
import { IAMProfile } from "./IAMProfile";
import { IAMLogin, IAMPortalSession } from "./IAMLogin";
import { IAMDialog, IAMDrawer } from "./IAMOverlays";
import { useIamMutations } from "./useIamMutations";
import { useIamOverlays } from "./useIamOverlays";
import { useIamSession } from "./useIamSession";
import "./iam.css";

type Tab = "users" | "roles" | "audit" | "profile";

function IAMTabsBar({
  zh, tabs, tab, setTab, user, onSignOut,
}: {
  zh: boolean; tabs: Tab[]; tab: Tab; setTab: (tab: Tab) => void; user: IAMUser; onSignOut: () => void;
}) {
  return (
    <div className="iam-tabs" role="tablist" aria-label={text(zh, "title")}>
      {tabs.map((entry) => (
        <button key={entry} type="button" role="tab" aria-selected={tab === entry} className={tab === entry ? "is-active" : ""} onClick={() => setTab(entry)}>
          {text(zh, entry)}
        </button>
      ))}
      <span className="iam-tabs-spacer" />
      <span className="iam-console-cobrand"><i aria-hidden="true" />{text(zh, "consoleEdition")}</span>
      <span className="iam-current-user">{user.username} · {text(zh, user.role)}</span>
      <button type="button" className="iam-signout" onClick={onSignOut}>{text(zh, "signOut")}</button>
    </div>
  );
}

// What stands in for the page while nobody is known to be signed in.
function IAMGate({ zh, session }: { zh: boolean; session: ReturnType<typeof useIamSession> }) {
  const gate = iamPortalEnabled() ? (
    <IAMPortalSession zh={zh} onRetry={session.retrySession} />
  ) : (
    <IAMLogin zh={zh} login={session.login} onRetry={session.retrySession} />
  );
  return !session.sessionChecked ? <div className="iam-state" role="status">{text(zh, "checkingSession")}</div> : gate;
}

function IAMAdminsOnly({ zh, onProfile }: { zh: boolean; onProfile: () => void }) {
  return (
    <div className="iam-content">
      <div className="iam-state">
        <p>{text(zh, "ordinaryUserNote")}</p>
        <button type="button" onClick={onProfile}>{text(zh, "profile")}</button>
      </div>
    </div>
  );
}

export function IAMPage({ zh }: { zh: boolean }) {
  const [tab, setTab] = useState<Tab>("users");
  const [role, setRole] = useState<IAMRole>("admin");
  const [userFilters, setUserFilters] = useState<UserFilters>(noUserFilters);
  const [auditFilters, setAuditFilters] = useState<AuditFilters>(noAuditFilters);
  const [toast, setToast] = useState("");
  const overlays = useIamOverlays();
  const session = useIamSession(zh, {
    onSignedIn: (user) => {
      setTab(user.role === "admin" ? "users" : "profile");
      setToast(text(zh, "signedIn"));
    },
    onSignedOut: () => {
      setTab("users");
      overlays.resetSelection();
    },
  });

  useEffect(() => {
    if (!toast) return;
    const timer = window.setTimeout(() => setToast(""), 4000);
    return () => window.clearTimeout(timer);
  }, [toast]);

  const roleOrder = session.stationOperatorEnabled ? [...standardRoles, "robot-operator" as const] : standardRoles;
  const { currentUser } = session;
  const targetUser = session.users.find((u) => u.id === overlays.dialog?.userId) ?? null;
  const drawerUser = session.users.find((u) => u.id === overlays.selectedUserId) ?? null;
  const drawerEvent = session.events.find((e) => e.id === overlays.selectedEventId) ?? null;
  const { saveUser, confirmUserAction, changePassword, revokeOtherSessions } = useIamMutations({
    zh, session, targetUser, notify: setToast, ...overlays,
  });

  const error = session.apiError && <p className="iam-error" role="alert">{session.apiError}</p>;
  const notice = toast && <div className="iam-toast" role="status" aria-live="polite">{toast}</div>;
  if (!currentUser)
    return (
      <div className="iam-page">
        {error}
        <IAMGate zh={zh} session={session} />
        {notice}
      </div>
    );

  const isAdmin = currentUser.role === "admin";
  const pages: Record<Tab, () => ReactNode> = {
    users: () => (
      <IAMUsers
        zh={zh} users={session.users} currentUserId={session.currentUserId} roleOrder={roleOrder}
        filters={userFilters} setFilters={setUserFilters}
        onCreate={(trigger) => overlays.openDialog("create", undefined, trigger)}
        onAction={overlays.openDialog} onSelect={overlays.selectFrom(overlays.setSelectedUserId)}
      />
    ),
    roles: () => <IAMRoles zh={zh} roleOrder={roleOrder} role={role} setRole={setRole} />,
    audit: () => (
      <IAMAudit
        zh={zh} events={session.events} filters={auditFilters} setFilters={setAuditFilters}
        onSelect={overlays.selectFrom(overlays.setSelectedEventId)}
      />
    ),
    profile: () => (
      <IAMProfile
        zh={zh} user={currentUser} sessions={session.sessions} currentSessionId={session.currentSessionId}
        events={session.events} busy={session.apiLoading}
        onChangePassword={changePassword} onRevokeOthers={revokeOtherSessions} onViewAudit={() => setTab("audit")}
      />
    ),
  };

  return (
    <div className="iam-page">
      <IAMTabsBar
        zh={zh} tabs={isAdmin ? ["users", "roles", "audit", "profile"] : ["profile"]} tab={tab} setTab={setTab}
        user={currentUser} onSignOut={() => void session.signOut()}
      />
      {session.apiLoading && <div className="iam-visually-hidden" role="status">{text(zh, "loading")}</div>}
      {error}
      {isAdmin || tab === "profile" ? pages[tab]() : <IAMAdminsOnly zh={zh} onProfile={() => setTab("profile")} />}
      <IAMDrawer
        zh={zh} drawerUser={drawerUser} drawerEvent={drawerEvent} sessions={session.sessions}
        currentUserId={session.currentUserId} covered={overlays.dialog !== null}
        onClose={overlays.closeDrawer} onAction={overlays.openDialog}
      />
      <IAMDialog
        zh={zh} overlays={overlays} targetUser={targetUser} roleOrder={roleOrder}
        stationOperatorEnabled={session.stationOperatorEnabled} busy={session.apiLoading}
        onSaveUser={saveUser} onConfirmAction={() => void confirmUserAction()}
      />
      {notice}
    </div>
  );
}
