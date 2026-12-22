import { useEffect, useRef, useState, type FormEvent } from "react";
import { clearAuthSession } from "../../api";
import { iamRoleText, iamText as text } from "./i18n";
import { IAMApiError, iamClient, tokenKey, userFromDto, type AuditEvent, type IAMRole, type IAMSessionView, type IAMUser } from "./api";
import { addressPath, iamPortalEnabled, persistNativeSession, returnToPortal, signOutOfConsole } from "./portal";
import { IAMUsers, noUserFilters, type UserFilters } from "./IAMUsers";
import { IAMRoles } from "./IAMRoles";
import { IAMAudit, noAuditFilters, type AuditFilters } from "./IAMAudit";
import { IAMProfile } from "./IAMProfile";
import { IAMLogin, IAMPortalSession } from "./IAMLogin";
import { IAMDialog, IAMDrawer, type DialogKind, type DialogState, type UserForm } from "./IAMOverlays";
import { useIamMutations } from "./useIamMutations";
import "./iam.css";

type Tab = "users" | "roles" | "audit" | "profile";

const standardRoles: IAMRole[] = ["admin", "operator", "viewer"];

async function authenticateBackend(name: string, password: string, zh: boolean): Promise<IAMUser> {
  const result = await iamClient.login(name, password);
  if (!result.ok || !result.token || !standardRoles.includes(result.role)) throw new Error(text(zh, "invalidLoginResponse"));
  persistNativeSession(result.token, result.role, result.user.username);
  return userFromDto(result.user);
}

function loginFailureMessage(error: unknown, zh: boolean): string {
  if (error instanceof IAMApiError && error.status === 403 && error.message === "account disabled") return text(zh, "accountDisabled");
  if (error instanceof IAMApiError && error.status === 401) return text(zh, "loginError");
  return error instanceof Error ? error.message : text(zh, "requestFailed");
}

async function fetchAccount(user: IAMUser) {
  const admin = user.role === "admin";
  const [sessions, directory, events] = await Promise.all([
    iamClient.sessions(user.id),
    admin ? iamClient.userDirectory() : undefined,
    admin ? iamClient.audit() : undefined,
  ]);
  return { sessions, directory, events };
}

function useIamLoginForm(
  zh: boolean,
  onAuthenticated: (user: IAMUser, onSignedIn: (user: IAMUser) => void) => Promise<void>,
) {
  const [loginName, setLoginName] = useState("");
  const [loginPassword, setLoginPassword] = useState("");
  const [loginError, setLoginError] = useState("");
  const [loginLoading, setLoginLoading] = useState(false);

  const signIn = async (event: FormEvent<HTMLFormElement>, onSignedIn: (user: IAMUser) => void) => {
    event.preventDefault();
    setLoginError("");
    if (!loginName.trim() || !loginPassword) { setLoginError(text(zh, "required")); return; }
    setLoginLoading(true);
    try {
      const user = await authenticateBackend(loginName.trim(), loginPassword, zh);
      setLoginPassword("");
      await onAuthenticated(user, onSignedIn);
    } catch (error) {
      setLoginError(loginFailureMessage(error, zh));
    } finally {
      setLoginLoading(false);
    }
  };

  const clearCredentials = () => { setLoginName(""); setLoginPassword(""); };
  return { loginName, setLoginName, loginPassword, setLoginPassword, loginError, setLoginError, loginLoading, signIn, clearCredentials };
}

function useNativeSignOutGuard(signOut: () => Promise<void>) {
  const signOutRef = useRef(signOut);
  signOutRef.current = signOut;
  useEffect(() => {
    // Behind the portal the console itself keeps native sign-out out (iam/portal.ts).
    if (iamPortalEnabled()) return;
    const onNativeSignOut = (event: MouseEvent) => {
      const button = (event.target as HTMLElement | null)?.closest?.(".account-popover button");
      if (!button || !/退出登录|Sign out|Log out/i.test(button.textContent ?? "")) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      document.querySelector<HTMLButtonElement>(".topbar-menu .avatar")?.click();
      void signOutRef.current();
    };
    document.addEventListener("click", onNativeSignOut, true);
    window.addEventListener("click", onNativeSignOut, true);
    return () => {
      document.removeEventListener("click", onNativeSignOut, true);
      window.removeEventListener("click", onNativeSignOut, true);
    };
  }, []);
}

async function performSignOut(zh: boolean): Promise<string> {
  try {
    await iamClient.logout();
    return "";
  } catch (error) {
    if (error instanceof IAMApiError && error.status === 401) return "";
    return error instanceof Error ? error.message : text(zh, "requestFailed");
  }
}

function useIamSession(zh: boolean, onToast: (message: string) => void, onResetUI: () => void) {
  const [stationOperatorEnabled, setStationOperatorEnabled] = useState(false);
  const [users, setUsers] = useState<IAMUser[]>([]);
  const [sessions, setSessions] = useState<IAMSessionView[]>([]);
  const [events, setEvents] = useState<AuditEvent[]>([]);
  const [currentUserId, setCurrentUserId] = useState<string | null>(null);
  const [currentSessionId, setCurrentSessionId] = useState<string | null>(null);
  const [apiLoading, setApiLoading] = useState(false);
  const [sessionChecked, setSessionChecked] = useState(false);
  const [sessionAttempt, setSessionAttempt] = useState(0);
  const [apiError, setApiError] = useState("");

  const applySessions = (loaded: IAMSessionView[]) => {
    setSessions(loaded);
    setCurrentSessionId(loaded.find((s) => s.current)?.id ?? null);
  };

  const loadAccount = async (user: IAMUser, isCurrent = () => true) => {
    const account = await fetchAccount(user);
    if (!isCurrent()) return;
    applySessions(account.sessions);
    if (!account.directory || !account.events) return;
    setUsers(account.directory.users);
    setStationOperatorEnabled(account.directory.stationOperatorEnabled);
    setEvents(account.events);
  };

  const login = useIamLoginForm(zh, async (user, onSignedIn) => {
    setUsers([user]);
    setCurrentUserId(user.id);
    onSignedIn(user);
    onToast(text(zh, "signedIn"));
    try { await loadAccount(user); } catch (error) { handleApiError(error); }
  });

  const handleApiError = (error: unknown) => {
    if (!(error instanceof IAMApiError && error.status === 401)) {
      setApiError(error instanceof Error ? error.message : text(zh, "requestFailed"));
      return;
    }
    if (iamPortalEnabled()) { void returnToPortal(addressPath(window.location)); return; }
    const hadSession = Boolean(sessionStorage.getItem(tokenKey));
    clearAuthSession();
    setCurrentUserId(null);
    setCurrentSessionId(null);
    if (hadSession) login.setLoginError(text(zh, "loginExpired"));
  };

  const retrySession = () => {
    setApiError("");
    setSessionChecked(false);
    setSessionAttempt((attempt) => attempt + 1);
  };

  useEffect(() => {
    let cancelled = false;
    setApiLoading(true);
    setApiError("");
    iamClient.me()
      .then(async ({ user: dto }) => {
        if (cancelled) return;
        const user = userFromDto(dto);
        setUsers([user]);
        setCurrentUserId(user.id);
        await loadAccount(user, () => !cancelled);
      })
      .catch((error) => { if (!cancelled) handleApiError(error); })
      .finally(() => { if (!cancelled) { setApiLoading(false); setSessionChecked(true); } });
    return () => { cancelled = true; };
  }, [sessionAttempt]);

  const signOut = async () => {
    if (iamPortalEnabled()) {
      await signOutOfConsole(addressPath(window.location));
      return;
    }
    setApiLoading(true);
    setApiError("");
    const error = await performSignOut(zh);
    if (error) setApiError(error);
    clearAuthSession();
    setCurrentUserId(null);
    setCurrentSessionId(null);
    login.clearCredentials();
    onResetUI();
    setApiLoading(false);
  };

  useNativeSignOutGuard(signOut);

  return {
    stationOperatorEnabled, users, setUsers, sessions, setSessions, events, setEvents,
    currentUser: users.find((u) => u.id === currentUserId) ?? null,
    currentUserId, setCurrentUserId, currentSessionId, setCurrentSessionId,
    loginName: login.loginName, setLoginName: login.setLoginName, loginPassword: login.loginPassword,
    setLoginPassword: login.setLoginPassword, loginError: login.loginError, loginLoading: login.loginLoading,
    apiLoading, setApiLoading, sessionChecked, apiError, setApiError,
    applySessions, handleApiError, retrySession, signIn: login.signIn, signOut,
  };
}

function useIamOverlays() {
  const [selectedUserId, setSelectedUserId] = useState<string | null>(null);
  const [selectedEventId, setSelectedEventId] = useState<string | null>(null);
  const [dialog, setDialog] = useState<DialogState>(null);
  const [form, setForm] = useState<UserForm>({ username: "", displayName: "", role: "operator", password: "" });
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [modalError, setModalError] = useState("");
  const drawerTriggerRef = useRef<HTMLElement | null>(null);
  const dialogTriggerRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (dialog) return;
    dialogTriggerRef.current?.focus();
    dialogTriggerRef.current = null;
  }, [dialog]);

  const closeDialog = () => setDialog(null);
  const closeDrawer = () => {
    setSelectedUserId(null); setSelectedEventId(null);
    drawerTriggerRef.current?.focus(); drawerTriggerRef.current = null;
  };
  const openDialog = (kind: DialogKind, user?: IAMUser, trigger?: HTMLElement) => {
    dialogTriggerRef.current = trigger ?? (document.activeElement as HTMLElement);
    setModalError(""); setNewPassword(""); setConfirmPassword("");
    setForm(user
      ? { username: user.username, displayName: user.displayName, role: user.role, password: "" }
      : { username: "", displayName: "", role: "operator", password: "" });
    setDialog({ kind, userId: user?.id });
  };
  const selectFrom = (select: (id: string) => void) => (id: string, trigger: HTMLElement) => {
    drawerTriggerRef.current = trigger; select(id);
  };
  const resetSelection = () => { setSelectedUserId(null); setSelectedEventId(null); };

  return {
    selectedUserId, setSelectedUserId, selectedEventId, setSelectedEventId,
    dialog, form, setForm, newPassword, setNewPassword, confirmPassword, setConfirmPassword,
    modalError, setModalError, openDialog, closeDialog, closeDrawer, selectFrom, resetSelection,
  };
}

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
      <span className="iam-current-user">{user.username} · {iamRoleText(zh, user.role)}</span>
      <button type="button" className="iam-signout" onClick={onSignOut}>{text(zh, "signOut")}</button>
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
  const session = useIamSession(zh, setToast, () => { setTab("users"); overlays.resetSelection(); });

  useEffect(() => {
    if (!toast) return;
    const timer = window.setTimeout(() => setToast(""), 4000);
    return () => window.clearTimeout(timer);
  }, [toast]);

  const roleOrder = session.stationOperatorEnabled ? [...standardRoles, "robot-operator" as const] : standardRoles;
  const isAdmin = session.currentUser?.role === "admin";
  const targetUser = session.users.find((u) => u.id === overlays.dialog?.userId) ?? null;
  const drawerUser = session.users.find((u) => u.id === overlays.selectedUserId) ?? null;
  const drawerEvent = session.events.find((e) => e.id === overlays.selectedEventId) ?? null;

  const { saveUser, confirmUserAction, changePassword, revokeOtherSessions } = useIamMutations({
    zh, session, dialog: overlays.dialog, targetUser, form: overlays.form, setForm: overlays.setForm,
    newPassword: overlays.newPassword, setNewPassword: overlays.setNewPassword,
    confirmPassword: overlays.confirmPassword, setConfirmPassword: overlays.setConfirmPassword,
    setModalError: overlays.setModalError, setSelectedUserId: overlays.setSelectedUserId,
    closeDialog: overlays.closeDialog, notify: setToast,
  });

  if (!session.currentUser) {
    const gate = iamPortalEnabled() ? (
      <IAMPortalSession zh={zh} onRetry={session.retrySession} />
    ) : (
      <IAMLogin
        zh={zh} loginName={session.loginName} setLoginName={session.setLoginName}
        loginPassword={session.loginPassword} setLoginPassword={session.setLoginPassword}
        loginError={session.loginError} loginLoading={session.loginLoading}
        onSubmit={(e) => void session.signIn(e, (u) => setTab(u.role === "admin" ? "users" : "profile"))}
        onRetry={session.retrySession}
      />
    );
    return (
      <div className="iam-page">
        {session.apiError && <p className="iam-error" role="alert">{session.apiError}</p>}
        {!session.sessionChecked ? <div className="iam-state" role="status">{text(zh, "checkingSession")}</div> : gate}
        {toast && <div className="iam-toast" role="status" aria-live="polite">{toast}</div>}
      </div>
    );
  }

  const tabs: Tab[] = isAdmin ? ["users", "roles", "audit", "profile"] : ["profile"];
  const pageContent = {
    users: <IAMUsers zh={zh} users={session.users} currentUserId={session.currentUserId} roleOrder={roleOrder} filters={userFilters} setFilters={setUserFilters} onCreate={(trigger) => overlays.openDialog("create", undefined, trigger)} onAction={overlays.openDialog} onSelect={overlays.selectFrom(overlays.setSelectedUserId)} />,
    roles: <IAMRoles zh={zh} roleOrder={roleOrder} role={role} setRole={setRole} />,
    audit: <IAMAudit zh={zh} events={session.events} filters={auditFilters} setFilters={setAuditFilters} onSelect={overlays.selectFrom(overlays.setSelectedEventId)} />,
    profile: <IAMProfile zh={zh} user={session.currentUser} sessions={session.sessions} currentSessionId={session.currentSessionId} events={session.events} busy={session.apiLoading} onChangePassword={changePassword} onRevokeOthers={revokeOtherSessions} onViewAudit={() => setTab("audit")} />,
  }[tab];

  return (
    <div className="iam-page">
      <IAMTabsBar zh={zh} tabs={tabs} tab={tab} setTab={setTab} user={session.currentUser} onSignOut={() => void session.signOut()} />
      {session.apiLoading && <div className="iam-visually-hidden" role="status">{text(zh, "loading")}</div>}
      {session.apiError && <p className="iam-error" role="alert">{session.apiError}</p>}
      {!isAdmin && tab !== "profile" ? (
        <div className="iam-content"><div className="iam-state"><p>{text(zh, "ordinaryUserNote")}</p><button type="button" onClick={() => setTab("profile")}>{text(zh, "profile")}</button></div></div>
      ) : pageContent}
      <IAMDrawer zh={zh} drawerUser={drawerUser} drawerEvent={drawerEvent} sessions={session.sessions} currentUserId={session.currentUserId} covered={overlays.dialog !== null} onClose={overlays.closeDrawer} onAction={overlays.openDialog} />
      <IAMDialog
        zh={zh} dialog={overlays.dialog} targetUser={targetUser} roleOrder={roleOrder}
        stationOperatorEnabled={session.stationOperatorEnabled} form={overlays.form} setForm={overlays.setForm}
        newPassword={overlays.newPassword} setNewPassword={overlays.setNewPassword} confirmPassword={overlays.confirmPassword}
        setConfirmPassword={overlays.setConfirmPassword} modalError={overlays.modalError} busy={session.apiLoading}
        onSaveUser={saveUser} onConfirmAction={() => void confirmUserAction()} onClose={overlays.closeDialog}
      />
      {toast && <div className="iam-toast" role="status" aria-live="polite">{toast}</div>}
    </div>
  );
}
