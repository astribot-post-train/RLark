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
  const taken = users.some((user) => user.username.toLowerCase() === username.toLowerCase() && user.id !== dialog.userId);
  if (taken) return text(zh, "duplicate");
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

// What a signed-in user does to their own account.
function useSelfServiceMutations(zh: boolean, session: IamSessionHandle, notify: (message: string) => void) {
  const changePassword = async (change: PasswordChange): Promise<string> => {
    const currentUser = session.currentUser!;
    const validation = validatePasswordChange(change, zh);
    if (validation) return validation;
    session.setApiLoading(true);
    session.setApiError("");
    try {
      await iamClient.changePassword({ currentPassword: change.current, newPassword: change.next });
      if (iamPortalEnabled()) {
        void signOutOfConsole("/admin/iam");
        return "";
      }
      notify(text(zh, "passwordUpdated"));
      session.setLoginName(currentUser.username);
      clearAuthSession();
      session.setCurrentUserId(null);
      session.setCurrentSessionId(null);
      return "";
    } catch (error) {
      // The form shows the refusal; only an ended session is the page's to handle.
      if (error instanceof ApiError && error.status === 401) session.handleApiError(error);
      return error instanceof Error ? error.message : text(zh, "requestFailed");
    } finally {
      session.setApiLoading(false);
    }
  };

  const revokeOtherSessions = async () => {
    const currentUser = session.currentUser!;
    const { sessions, currentSessionId } = session;
    const isOtherLiveSession = (entry: IAMSessionView) =>
      entry.userId === currentUser.id && !entry.revokedAt && entry.id !== currentSessionId;
    if (!sessions.some(isOtherLiveSession)) return;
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

interface IamMutationInputs {
  zh: boolean;
  session: IamSessionHandle;
  dialog: DialogState;
  targetUser: IAMUser | null;
  form: UserForm;
  setForm: (update: (prev: UserForm) => UserForm) => void;
  newPassword: string;
  setNewPassword: (password: string) => void;
  confirmPassword: string;
  setConfirmPassword: (password: string) => void;
  setModalError: (error: string) => void;
  setSelectedUserId: (update: (current: string | null) => string | null) => void;
  closeDialog: () => void;
  notify: (message: string) => void;
}

// Runs one administrator request: a refusal stays in the open dialog, a success closes it and reloads the lists.
function useAdminCall({ zh, session, setModalError, closeDialog, notify }: IamMutationInputs) {
  const reload = async (withSessions: boolean) => {
    const [directory, events, sessions] = await Promise.all([
      iamClient.userDirectory(),
      iamClient.audit(),
      withSessions ? iamClient.sessions(session.currentUser!.id) : undefined,
    ]);
    session.setUsers(directory.users);
    session.setEvents(events);
    if (sessions) session.applySessions(sessions);
  };

  return async (work: () => Promise<unknown>, success: IAMMessage, withSessions = false) => {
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
      await reload(withSessions);
    } catch (error) {
      session.handleApiError(error);
    } finally {
      session.setApiLoading(false);
    }
  };
}

export function useIamMutations(inputs: IamMutationInputs) {
  const { zh, session, dialog, targetUser, form, setForm, newPassword, confirmPassword, setModalError } = inputs;
  const selfService = useSelfServiceMutations(zh, session, inputs.notify);
  const adminCall = useAdminCall(inputs);

  const createUser = async () => {
    await iamClient.createUser({
      username: form.username.trim(),
      displayName: form.displayName.trim(),
      role: form.role,
      password: form.password,
    });
    setForm((prev) => ({ ...prev, password: "" }));
  };

  const saveUser = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const error = validateUserForm(form, dialog!, session.users, zh);
    if (error) {
      setModalError(error);
      return;
    }
    if (dialog!.kind === "create") {
      await adminCall(createUser, "createSuccess");
      return;
    }
    const changes = { displayName: form.displayName.trim(), role: form.role };
    await adminCall(() => iamClient.updateUser(targetUser!.id, changes), "editSuccess");
  };

  const resetPassword = async (user: IAMUser) => {
    if (newPassword.length < 8 || newPassword !== confirmPassword) {
      setModalError(text(zh, newPassword.length < 8 ? "minPassword" : "mismatch"));
      return;
    }
    await adminCall(async () => {
      await iamClient.resetPassword(user.id, newPassword);
      inputs.setNewPassword("");
      inputs.setConfirmPassword("");
    }, "resetSuccess", true);
  };

  const setDisabled = ({ id, displayName, role }: IAMUser, disabled: boolean) =>
    adminCall(() => iamClient.updateUser(id, { displayName, role, disabled }), disabled ? "disableSuccess" : "enableSuccess");

  const deleteUser = ({ id }: IAMUser) =>
    adminCall(async () => {
      await iamClient.removeUser(id);
      inputs.setSelectedUserId((current) => (current === id ? null : current));
    }, "deleteSuccess");

  const confirmUserAction = async () => {
    const user = targetUser!;
    switch (dialog!.kind) {
      case "reset": return resetPassword(user);
      case "disable": return setDisabled(user, true);
      case "enable": return setDisabled(user, false);
      case "delete": return deleteUser(user);
    }
  };

  return { saveUser, confirmUserAction, ...selfService };
}
