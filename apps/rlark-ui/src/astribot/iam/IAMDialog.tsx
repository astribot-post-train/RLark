import { useRef, type FormEvent } from "react";
import { X } from "lucide-react";
import { iamText as text, type IAMMessage } from "./i18n";
import type { IAMRole, IAMUser } from "./api";
import { useModalKeyboard } from "./parts";
import { trapFocus } from "../components/dialogKeyboard";
import { TextField } from "../components/TextField";
import type { IamOverlays } from "./useIamOverlays";

const confirmationCopy: Record<"disable" | "enable" | "delete", IAMMessage> = {
  disable: "disablePrompt",
  enable: "enablePrompt",
  delete: "deletePrompt",
};

type DialogBodyProps = {
  zh: boolean;
  overlays: IamOverlays;
  busy: boolean;
};

// What went wrong, what the dialog does and the way out. Without onConfirm its button submits the form it is in.
function DialogFooter({ zh, overlays, busy, label, danger = false, onConfirm }: DialogBodyProps & {
  label: IAMMessage;
  danger?: boolean;
  onConfirm?: () => void;
}) {
  return (
    <>
      {overlays.modalError && <p className="iam-error" role="alert">{overlays.modalError}</p>}
      <div className="iam-modal-actions">
        <button
          className={danger ? "iam-danger" : "iam-primary"}
          type={onConfirm ? "button" : "submit"}
          disabled={busy}
          onClick={onConfirm}
        >
          {text(zh, label)}
        </button>
        <button type="button" onClick={overlays.closeDialog}>{text(zh, "cancel")}</button>
      </div>
    </>
  );
}

function IAMUserForm({ zh, overlays, busy, editing, roleOrder, stationOperatorEnabled, onSubmit }: DialogBodyProps & {
  editing: boolean;
  roleOrder: IAMRole[];
  stationOperatorEnabled: boolean;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
}) {
  const { form, setForm } = overlays;
  return (
    <form className="iam-form" onSubmit={onSubmit}>
      <TextField
        className="iam-field" label={text(zh, "username")} autoComplete="username" readOnly={editing}
        value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })}
      />
      <TextField
        className="iam-field" label={text(zh, "displayName")}
        value={form.displayName} onChange={(e) => setForm({ ...form, displayName: e.target.value })}
      />
      <label className="iam-field">
        <span>{text(zh, "role")}</span>
        <select value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value as IAMRole })}>
          {form.role === "robot-operator" && !stationOperatorEnabled && (
            <option value="robot-operator">{text(zh, form.role)}</option>
          )}
          {roleOrder.map((entry) => <option key={entry} value={entry}>{text(zh, entry)}</option>)}
        </select>
      </label>
      {!editing && (
        <TextField
          className="iam-field" label={text(zh, "initialPassword")} type="password" autoComplete="new-password"
          value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })}
        />
      )}
      <DialogFooter zh={zh} overlays={overlays} busy={busy} label={editing ? "save" : "createUser"} />
    </form>
  );
}

function IAMResetForm({ zh, overlays, busy, onConfirm }: DialogBodyProps & { onConfirm: () => void }) {
  return (
    <form
      className="iam-form"
      onSubmit={(event) => {
        event.preventDefault();
        onConfirm();
      }}
    >
      <p>{text(zh, "resetPrompt")}</p>
      <TextField
        className="iam-field" label={text(zh, "newPassword")} type="password" autoComplete="new-password"
        value={overlays.newPassword} onChange={(e) => overlays.setNewPassword(e.target.value)}
      />
      <TextField
        className="iam-field" label={text(zh, "confirmPassword")} type="password" autoComplete="new-password"
        value={overlays.confirmPassword} onChange={(e) => overlays.setConfirmPassword(e.target.value)}
      />
      <DialogFooter zh={zh} overlays={overlays} busy={busy} label="reset" />
    </form>
  );
}

function IAMConfirmation({ zh, overlays, busy, kind, user, onConfirm }: DialogBodyProps & {
  kind: keyof typeof confirmationCopy;
  user: IAMUser;
  onConfirm: () => void;
}) {
  const question = text(zh, confirmationCopy[kind]);
  return (
    <div className="iam-form">
      <p>{kind === "delete" ? `${user.username} · ${question}` : question}</p>
      <DialogFooter
        zh={zh} overlays={overlays} busy={busy}
        label={kind} danger={kind === "delete"} onConfirm={onConfirm}
      />
    </div>
  );
}

export function IAMDialog({
  zh, overlays, busy, targetUser, roleOrder, stationOperatorEnabled, onSaveUser, onConfirmAction,
}: DialogBodyProps & {
  targetUser: IAMUser | null;
  roleOrder: IAMRole[];
  stationOperatorEnabled: boolean;
  onSaveUser: (event: FormEvent<HTMLFormElement>) => void;
  onConfirmAction: () => void;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);
  const { dialog, closeDialog } = overlays;
  useModalKeyboard(dialogRef, dialog, closeDialog);
  // The account may have gone with the last reload of the list.
  if (!dialog || (dialog.kind !== "create" && !targetUser)) return null;

  const shared = { zh, overlays, busy };
  const body = () => {
    switch (dialog.kind) {
      case "create":
      case "edit":
        return (
          <IAMUserForm
            {...shared} editing={dialog.kind === "edit"} roleOrder={roleOrder}
            stationOperatorEnabled={stationOperatorEnabled} onSubmit={onSaveUser}
          />
        );
      case "reset":
        return <IAMResetForm {...shared} onConfirm={onConfirmAction} />;
      default:
        return <IAMConfirmation {...shared} kind={dialog.kind} user={targetUser!} onConfirm={onConfirmAction} />;
    }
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
          <h2 id="iam-dialog-title">{text(zh, dialog.kind === "create" ? "createUser" : dialog.kind)}</h2>
          <button type="button" className="iam-icon-button" aria-label={text(zh, "close")} onClick={closeDialog}>
            <X size={18} />
          </button>
        </div>
        {body()}
      </div>
    </div>
  );
}
