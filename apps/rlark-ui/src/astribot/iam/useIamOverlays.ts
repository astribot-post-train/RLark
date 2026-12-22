import { useEffect, useRef, useState } from "react";
import type { IAMRole, IAMUser } from "./api";
import type { UserAction } from "./IAMUsers";

export type DialogKind = "create" | UserAction;
export type DialogState = { kind: DialogKind; userId?: string } | null;
export type UserForm = { username: string; displayName: string; role: IAMRole; password: string };
export type IamOverlays = ReturnType<typeof useIamOverlays>;

const blankForm: UserForm = { username: "", displayName: "", role: "operator", password: "" };

// The drawer and the dialog over the page: what each is about and what is typed in it. Closing one gives the focus
// back to what opened it.
export function useIamOverlays() {
  const [selectedUserId, setSelectedUserId] = useState<string | null>(null);
  const [selectedEventId, setSelectedEventId] = useState<string | null>(null);
  const [dialog, setDialog] = useState<DialogState>(null);
  const [form, setForm] = useState<UserForm>(blankForm);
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
  const resetSelection = () => {
    setSelectedUserId(null);
    setSelectedEventId(null);
  };
  const closeDrawer = () => {
    resetSelection();
    drawerTriggerRef.current?.focus();
    drawerTriggerRef.current = null;
  };
  const openDialog = (kind: DialogKind, user?: IAMUser, trigger?: HTMLElement) => {
    dialogTriggerRef.current = trigger ?? (document.activeElement as HTMLElement);
    setModalError("");
    setNewPassword("");
    setConfirmPassword("");
    setForm(
      user ? { username: user.username, displayName: user.displayName, role: user.role, password: "" } : blankForm,
    );
    setDialog({ kind, userId: user?.id });
  };
  const selectFrom = (select: (id: string) => void) => (id: string, trigger: HTMLElement) => {
    drawerTriggerRef.current = trigger;
    select(id);
  };

  return {
    selectedUserId,
    setSelectedUserId,
    selectedEventId,
    setSelectedEventId,
    dialog,
    form,
    setForm,
    newPassword,
    setNewPassword,
    confirmPassword,
    setConfirmPassword,
    modalError,
    setModalError,
    openDialog,
    closeDialog,
    closeDrawer,
    selectFrom,
    resetSelection,
  };
}
