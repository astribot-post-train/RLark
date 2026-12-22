import type { FormEvent } from "react";
import { ApiError, clearAuthSession } from "../../api";
import { iamText as text, type IAMMessage } from "./i18n";
import type { AuditEvent, IAMSessionView, IAMUser } from "./api";
import { iamClient } from "./client";
import { iamPortalEnabled, signOutOfConsole } from "./portal";
import type { PasswordChange } from "./IAMProfile";
import type { DialogState, UserForm } from "./useIamOverlays";

export interface IamSessionHandle {
  users: IAMUser[];
  setUsers: (update: IAMUser[] | ((prev: IAMUser[]) => IAMUser[])) => void;
  sessions: IAMSessionView[];
  setEvents: (update: AuditEvent[] | ((prev: AuditEvent[]) => AuditEvent[])) => void;
  currentUser: IAMUser | null;
  currentSessionId: string | null;
  setCurrentUserId: (id: string | null) => void;
  setCurrentSessionId: (id: string | null) => void;
  setLoginName: (name: string) => void;
  setApiLoading: (loading: boolean) => void;
  setApiError: (error: string) => void;
  applySessions: (loaded: IAMSessionView[]) => void;
  handleApiError: (error: unknown) => void;
}

function validateUserForm(form: UserForm, dialog: NonNullable<DialogState>, users: IAMUser[], zh: boolean): string {
  const username = form.username.trim();
  const displayName = form.displayName.trim();
  const creating = dialog.kind === "create";
  if (!username || !displayName) return text(zh, "required");
  if (creating && !/^[a-z0-9][a-z0-9_-]{2,31}$/.test(username)) return text(zh, "badUsername");
  if (users.some((u) => u.username.toLowerCase() === username.toLowerCase() && u.id !== dialog.userId)) return text(zh, "duplicate");
  if (creating && form.password.length < 8) return text(zh, "minPassword");
  return "";
}

function validatePasswordChange({ current, next, confirm }: PasswordChange, zh: boolean): string {
  if (!current || !next || !confirm) return text(zh, "required");
  if (next.length < 8) return text(zh, "minPassword");
  if (next !== confirm) return text(zh, "mismatch");
  if (next === current) return text(zh, "samePassword");
  return "";
}

function useSelfServiceMutations(zh: boolean, session: IamSessionHandle, notify: (message: string) => void) {
  const changePassword = async (change: PasswordChange): Promise<string> => {
    const currentUser = session.currentUser!;
    const validation = validatePasswordChange(change, zh);
    if (validation) return validation;
    session.setApiLoading(true);
    session.setApiError("");
    try {
      await iamClient.changePassword({ currentPassword: change.current, newPassword: change.next });
      if (iamPortalEnabled()) { void signOutOfConsole("/admin/iam"); return ""; }
      notify(text(zh, "passwordUpdated"));
      session.setLoginName(currentUser.username);
      clearAuthSession();
      session.setCurrentUserId(null);
      session.setCurrentSessionId(null);
      return "";
    } catch (error) {
      session.handleApiError(error);
      return error instanceof Error ? error.message : text(zh, "requestFailed");
    } finally {
      session.setApiLoading(false);
    }
  };

  const revokeOtherSessions = async () => {
    const currentUser = session.currentUser!;
    const { sessions, currentSessionId } = session;
    if (!sessions.some((s) => s.userId === currentUser.id && !s.revokedAt && s.id !== currentSessionId)) return;
    session.setApiLoading(true);
    session.setApiError("");
    try {
      await iamClient.revokeOtherSessions();
      session.applySessions(await iamClient.sessions(currentUser.id));
      notify(text(zh, "otherSessionsRevoked"));
    } catch (error) {
      session.handleApiError(error);
    } finally {
      session.setApiLoading(false);
    }
  };

  return { changePassword, revokeOtherSessions };
}

export function useIamMutations({
  zh, session, dialog, targetUser, form, setForm, newPassword, setNewPassword,
  confirmPassword, setConfirmPassword, setModalError, setSelectedUserId, closeDialog, notify,
}: {
  zh: boolean; session: IamSessionHandle; dialog: DialogState; targetUser: IAMUser | null;
  form: UserForm; setForm: (update: UserForm | ((prev: UserForm) => UserForm)) => void;
  newPassword: string; setNewPassword: (v: string) => void;
  confirmPassword: string; setConfirmPassword: (v: string) => void;
  setModalError: (v: string) => void;
  setSelectedUserId: (update: string | null | ((cur: string | null) => string | null)) => void;
  closeDialog: () => void; notify: (message: string) => void;
}) {
  const isAdmin = session.currentUser?.role === "admin";
  const selfService = useSelfServiceMutations(zh, session, notify);

  const adminCall = async (work: () => Promise<unknown>, success: IAMMessage, refreshSessions = false) => {
    session.setApiLoading(true);
    session.setApiError("");
    setModalError("");
    try {
      await work();
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) session.handleApiError(error);
      else setModalError(error instanceof Error ? error.message : text(zh, "requestFailed"));
      session.setApiLoading(false);
      return;
    }
    notify(text(zh, success));
    closeDialog();
    try {
      const [directory, freshEvents, freshSessions] = await Promise.all([
        iamClient.userDirectory(),
        iamClient.audit(),
        refreshSessions ? iamClient.sessions(session.currentUser!.id) : undefined,
      ]);
      session.setUsers(directory.users);
      session.setEvents(freshEvents);
      if (freshSessions) session.applySessions(freshSessions);
    } catch (error) {
      session.handleApiError(error);
    } finally {
      session.setApiLoading(false);
    }
  };

  const saveUser = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!isAdmin || !dialog) return;
    const error = validateUserForm(form, dialog, session.users, zh);
    if (error) { setModalError(error); return; }
    const creating = dialog.kind === "create";
    await adminCall(async () => {
      if (creating) {
        await iamClient.createUser({ username: form.username.trim(), displayName: form.displayName.trim(), role: form.role, password: form.password });
        setForm((prev) => ({ ...prev, password: "" }));
      } else if (targetUser) {
        await iamClient.updateUser(targetUser.id, { displayName: form.displayName.trim(), role: form.role });
      }
    }, creating ? "createSuccess" : "editSuccess");
  };

  const confirmUserAction = async () => {
    if (!dialog || !targetUser || !isAdmin) return;
    const kind = dialog.kind;
    if (kind === "reset") {
      if (newPassword.length < 8) { setModalError(text(zh, "minPassword")); return; }
      if (newPassword !== confirmPassword) { setModalError(text(zh, "mismatch")); return; }
    }
    const work = {
      reset: async () => { await iamClient.resetPassword(targetUser.id, newPassword); setNewPassword(""); setConfirmPassword(""); },
      disable: () => iamClient.updateUser(targetUser.id, { displayName: targetUser.displayName, role: targetUser.role, disabled: true }),
      enable: () => iamClient.updateUser(targetUser.id, { displayName: targetUser.displayName, role: targetUser.role, disabled: false }),
      delete: async () => { await iamClient.removeUser(targetUser.id); setSelectedUserId((cur) => (cur === targetUser.id ? null : cur)); },
    }[kind as "reset" | "disable" | "enable" | "delete"];
    await adminCall(work, `${kind}Success` as IAMMessage, kind === "reset");
  };

  return { saveUser, confirmUserAction, ...selfService };
}
