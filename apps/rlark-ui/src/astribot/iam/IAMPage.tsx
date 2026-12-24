import { useEffect, useState } from "react";
import { iamText as text } from "./i18n";
import { standardRoles, type IAMRole, type IAMUser } from "./api";
import { iamPortalEnabled } from "./portal";
import { IAMUsers, noUserFilters, type UserFilters } from "./IAMUsers";
import { IAMRoles } from "./IAMRoles";
import { IAMAudit, noAuditFilters, type AuditFilters } from "./IAMAudit";
import { IAMProfile, type PasswordChange } from "./IAMProfile";
import { IAMLogin, IAMPortalSession } from "./IAMLogin";
import { IAMDialog } from "./IAMDialog";
import { IAMDrawer } from "./IAMDrawer";
import { useIamMutations } from "./useIamMutations";
import { useIamOverlays, type IamOverlays } from "./useIamOverlays";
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

// The tab shown and what is chosen and filtered in each, kept from one tab to another.
function useTabs() {
  const [tab, setTab] = useState<Tab>("users");
  const [role, setRole] = useState<IAMRole>("admin");
  const [userFilters, setUserFilters] = useState<UserFilters>(noUserFilters);
  const [auditFilters, setAuditFilters] = useState<AuditFilters>(noAuditFilters);
  return { tab, setTab, role, setRole, userFilters, setUserFilters, auditFilters, setAuditFilters };
}

// A message that goes by itself.
function useToast() {
  const [toast, setToast] = useState("");
  useEffect(() => {
    if (!toast) return;
    const timer = window.setTimeout(() => setToast(""), 4000);
    return () => window.clearTimeout(timer);
  }, [toast]);
  return [toast, setToast] as const;
}

function IAMTabContent({
  zh, user, tabs, roleOrder, session, overlays, onChangePassword, onRevokeOthers,
}: {
  zh: boolean; user: IAMUser; tabs: ReturnType<typeof useTabs>; roleOrder: IAMRole[];
  session: ReturnType<typeof useIamSession>; overlays: IamOverlays;
  onChangePassword: (change: PasswordChange) => Promise<string>; onRevokeOthers: () => void;
}) {
  if (user.role !== "admin" && tabs.tab !== "profile")
    return <IAMAdminsOnly zh={zh} onProfile={() => tabs.setTab("profile")} />;
  switch (tabs.tab) {
    case "users":
      return (
        <IAMUsers
          zh={zh} users={session.users} currentUserId={session.currentUserId} roleOrder={roleOrder}
          filters={tabs.userFilters} setFilters={tabs.setUserFilters}
          onCreate={(trigger) => overlays.openDialog("create", undefined, trigger)}
          onAction={overlays.openDialog} onSelect={overlays.selectFrom(overlays.setSelectedUserId)}
        />
      );
    case "roles":
      return <IAMRoles zh={zh} roleOrder={roleOrder} role={tabs.role} setRole={tabs.setRole} />;
    case "audit":
      return (
        <IAMAudit
          zh={zh} events={session.events} filters={tabs.auditFilters} setFilters={tabs.setAuditFilters}
          onSelect={overlays.selectFrom(overlays.setSelectedEventId)}
        />
      );
    case "profile":
      return (
        <IAMProfile
          zh={zh} user={user} sessions={session.sessions} currentSessionId={session.currentSessionId}
          events={session.events} busy={session.apiLoading}
          onChangePassword={onChangePassword} onRevokeOthers={onRevokeOthers} onViewAudit={() => tabs.setTab("audit")}
        />
      );
  }
}

export function IAMPage({ zh }: { zh: boolean }) {
  const tabs = useTabs();
  const [toast, setToast] = useToast();
  const overlays = useIamOverlays();
  const session = useIamSession(zh, {
    onSignedIn: (user) => {
      tabs.setTab(user.role === "admin" ? "users" : "profile");
      setToast(text(zh, "signedIn"));
    },
    onSignedOut: () => {
      tabs.setTab("users");
      overlays.resetSelection();
    },
  });
  const { currentUser, stationOperatorEnabled } = session;
  const roleOrder = stationOperatorEnabled ? [...standardRoles, "robot-operator" as const] : standardRoles;
  const targetUser = session.users.find((user) => user.id === overlays.dialog?.userId) ?? null;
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

  return (
    <div className="iam-page">
      <IAMTabsBar
        zh={zh} tabs={currentUser.role === "admin" ? ["users", "roles", "audit", "profile"] : ["profile"]}
        tab={tabs.tab} setTab={tabs.setTab} user={currentUser} onSignOut={() => void session.signOut()}
      />
      {session.apiLoading && <div className="iam-visually-hidden" role="status">{text(zh, "loading")}</div>}
      {error}
      <IAMTabContent
        zh={zh} user={currentUser} tabs={tabs} roleOrder={roleOrder} session={session} overlays={overlays}
        onChangePassword={changePassword} onRevokeOthers={revokeOtherSessions}
      />
      <IAMDrawer
        zh={zh}
        drawerUser={session.users.find((user) => user.id === overlays.selectedUserId) ?? null}
        drawerEvent={session.events.find((event) => event.id === overlays.selectedEventId) ?? null}
        sessions={session.sessions} currentUserId={session.currentUserId} covered={overlays.dialog !== null}
        onClose={overlays.closeDrawer} onAction={overlays.openDialog}
      />
      <IAMDialog
        zh={zh} overlays={overlays} targetUser={targetUser} roleOrder={roleOrder}
        stationOperatorEnabled={stationOperatorEnabled} busy={session.apiLoading}
        onSaveUser={saveUser} onConfirmAction={() => void confirmUserAction()}
      />
      {notice}
    </div>
  );
}
