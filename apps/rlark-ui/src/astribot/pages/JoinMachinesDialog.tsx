import { useEffect, useRef, type RefObject } from "react";
import { createPortal } from "react-dom";
import { KeyRound, X } from "lucide-react";
import { overlayContainer } from "../../utils/overlayContainer";
import { trapFocus, useNodeDialog } from "../components/dialogKeyboard";
import { bilingual } from "../i18n";
import type { Machine } from "../lib/machine";
import type { NodeClasses } from "../lib/nodeClass";
import { RobotClassCredentials } from "./JoinMachinesCredentials";
import { JoinMachinesFeedback } from "./JoinMachinesFeedback";
import { RobotProfileFields, SelectedMachinesList, ServerJoinFields } from "./JoinMachinesFields";
import { useJoinMachinesForm, type JoinMachinesForm, type MachineKindChoice } from "./useJoinMachinesForm";
import { useJoinMachinesSubmit } from "./useJoinMachinesSubmit";
import "./JoinMachinesDialog.css";

function DialogHead({
  count,
  clusterName,
  pending,
  zh,
  onClose,
}: {
  count: number;
  clusterName: string;
  pending: boolean;
  zh: boolean;
  onClose: () => void;
}) {
  const t = bilingual(zh);
  return (
    <header className="astribot-node-dialog-head join-machines-head">
      <span className="astribot-node-dialog-icon join-machines-icon">
        <KeyRound size={19} aria-hidden="true" />
      </span>
      <div className="astribot-node-dialog-heading join-machines-heading">
        <span className="eyebrow">{t("确认入网", "Confirm join")}</span>
        <h2 id="join-machines-title">
          {t(`加入 ${count} 台机器`, `Join ${count} ${count === 1 ? "machine" : "machines"}`)}
        </h2>
        <p id="join-machines-description">
          {t("目标集群", "Target cluster")} <strong>{clusterName}</strong>
          {t(" · 口令按机型分组填写。", " · Passwords are entered once per NodeClass.")}
        </p>
      </div>
      <button
        type="button"
        className="icon-button"
        onClick={onClose}
        disabled={pending}
        aria-label={t("关闭", "Close")}
      >
        <X size={17} />
      </button>
    </header>
  );
}

function MachineTypeSelect({
  value,
  single,
  pending,
  zh,
  onChange,
}: {
  value: MachineKindChoice;
  single: boolean;
  pending: boolean;
  zh: boolean;
  onChange: (value: MachineKindChoice) => void;
}) {
  const t = bilingual(zh);
  return (
    <label className="join-machines-field astribot-input-group">
      <span>{t("机器类型", "Machine type")}</span>
      <select
        value={value}
        onChange={(event) => onChange(event.target.value as MachineKindChoice)}
        disabled={pending}
      >
        <option value="Unknown">{t("选择类型", "Choose type")}</option>
        <option value="Robot">Robot · {t("机器人（机型预设）", "robot profile")}</option>
        <option value="Server" disabled={!single}>
          Server · {t("普通服务器（SSH）", "server over SSH")}
        </option>
      </select>
    </label>
  );
}

type JoinPartProps = {
  form: JoinMachinesForm;
  submission: ReturnType<typeof useJoinMachinesSubmit>;
  machines: Machine[];
  classes: NodeClasses;
  zh: boolean;
};

function RobotJoinFields({
  form,
  submission: { pending, setProblem, setError },
  machines,
  classes,
  passwordRef,
  zh,
}: JoinPartProps & { passwordRef: RefObject<HTMLInputElement | null> }) {
  return (
    <>
      {(form.unclassified || machines.length === 1) && (
        <RobotProfileFields form={form} classes={classes} pending={pending} zh={zh} />
      )}
      <RobotClassCredentials
        groups={form.groups}
        credentials={form.credentials}
        pending={pending}
        passwordRef={passwordRef}
        zh={zh}
        onUpdate={(name, patch) => {
          form.setCredential(name, patch);
          setProblem("");
          setError("");
        }}
      />
    </>
  );
}

function DialogBody({ onUseCode, ...part }: JoinPartProps & { onUseCode: () => void }) {
  const { form, submission, machines, zh } = part;
  const { machineType, selectedMachine } = form;
  const { pending, setProblem } = submission;
  const passwordRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    passwordRef.current?.focus();
  }, []);
  return (
    <div className="modal-body astribot-node-dialog-body join-machines-body">
      <SelectedMachinesList
        machines={machines}
        machineType={machineType}
        numbers={form.numbers}
        pending={pending}
        zh={zh}
        onNumberChange={(name, value) => {
          form.setNumber(name, value);
          setProblem("");
        }}
      />
      <MachineTypeSelect
        value={machineType}
        single={machines.length === 1}
        pending={pending}
        zh={zh}
        onChange={(value) => {
          form.setMachineType(value);
          setProblem("");
        }}
      />
      {machineType === "Robot" && <RobotJoinFields {...part} passwordRef={passwordRef} />}
      {machineType === "Server" && selectedMachine && (
        <ServerJoinFields
          machine={selectedMachine}
          server={form.server}
          pending={pending}
          relayRetrying={submission.relayRetrying}
          zh={zh}
          onChange={(patch) => form.setServer((current) => ({ ...current, ...patch }))}
        />
      )}
      <JoinMachinesFeedback
        machineType={machineType}
        machines={machines}
        submission={submission}
        zh={zh}
        onUseCode={onUseCode}
      />
    </div>
  );
}

function DialogFoot({
  pending,
  disabled,
  zh,
  onClose,
  onSubmit,
}: {
  pending: boolean;
  disabled: boolean;
  zh: boolean;
  onClose: () => void;
  onSubmit: () => void;
}) {
  const t = bilingual(zh);
  return (
    <footer className="join-machines-foot">
      <span>{t("密码不会出现在 URL 或日志中。", "Passwords never appear in a URL or the logs.")}</span>
      <div>
        <button type="button" className="secondary-button" onClick={onClose} disabled={pending}>
          {t("取消", "Cancel")}
        </button>
        <button type="button" className="primary-button" onClick={onSubmit} disabled={disabled}>
          {pending ? t("提交中…", "Submitting…") : t("确认加入", "Confirm join")}
        </button>
      </div>
    </footer>
  );
}

type JoinMachinesDialogProps = {
  zh: boolean;
  clusterID: string;
  clusterName: string;
  machines: Machine[];
  classes: NodeClasses;
  labels: Record<string, string>;
  canSubmitMachines: () => boolean;
  onUseCode: () => void;
  onClose: () => void;
  onJoined: (joined: string[]) => Promise<unknown>;
};

// Confirms the batch before admitting it: one password block per NodeClass, because every machine of a class logs in
// with the same accounts. A stored password may be kept by leaving the field empty; a new one is written to the class
// and used for this join. Nothing typed here is read back.
export function JoinMachinesDialog({
  zh,
  clusterID,
  clusterName,
  machines,
  classes,
  labels,
  canSubmitMachines,
  onClose,
  onJoined,
  onUseCode,
}: JoinMachinesDialogProps) {
  const form = useJoinMachinesForm(machines, classes);
  const submission = useJoinMachinesSubmit({
    ...form,
    zh,
    clusterID,
    machines,
    labels,
    canSubmitMachines,
    onJoined,
    onClose,
  });
  const { pending } = submission;
  useNodeDialog(onClose, pending);

  const { machineType, groups } = form;
  const submitDisabled =
    pending || machineType === "Unknown" || (machineType === "Robot" && groups.length === 0);

  return createPortal(
    <div className="modal-backdrop join-machines-backdrop">
      <section
        className="modal astribot-node-dialog join-machines-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="join-machines-title"
        aria-describedby="join-machines-description"
        aria-busy={pending}
        onKeyDown={trapFocus}
      >
        <DialogHead count={machines.length} clusterName={clusterName} pending={pending} zh={zh} onClose={onClose} />
        <DialogBody
          form={form}
          submission={submission}
          machines={machines}
          classes={classes}
          zh={zh}
          onUseCode={onUseCode}
        />
        <DialogFoot
          pending={pending}
          disabled={submitDisabled}
          zh={zh}
          onClose={onClose}
          onSubmit={submission.submit}
        />
      </section>
    </div>,
    overlayContainer(),
  );
}
