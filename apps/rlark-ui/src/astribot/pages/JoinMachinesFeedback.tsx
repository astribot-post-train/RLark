import { KeyRound } from "lucide-react";
import { bilingual } from "../i18n";
import type { AdmittedMachine, Machine } from "../lib/machine";
import type { MachineKindChoice } from "./useJoinMachinesForm";
import type { useJoinMachinesSubmit } from "./useJoinMachinesSubmit";

function passwordNote(machineType: MachineKindChoice, zh: boolean): string {
  const t = bilingual(zh);
  const notes = {
    Unknown: "",
    Robot: t(
      "口令保存为该机型的凭据；AstriGuard 只显示是否已录入，不显示内容。下次同机型可留空。",
      "The password is saved as the class credential. AstriGuard only shows whether it is stored, never its value. Later joins of the class can leave it empty.",
    ),
    Server: t(
      "SSH 口令仅用于此次远程入网，AstriGuard 不会保存。",
      "The SSH password is used for this join only and is not stored.",
    ),
  };
  return notes[machineType];
}

function AdmissionAnswers({
  answers,
  machines,
  zh,
}: {
  answers: AdmittedMachine[];
  machines: Machine[];
  zh: boolean;
}) {
  const t = bilingual(zh);
  if (answers.length === 0) return null;
  const refused = answers.filter((answer) => !answer.admitted);
  if (refused.length === 0) {
    return (
      <div className="join-machines-success" role="status">
        {t("已提交，入网在服务端继续。", "Submitted. The join continues on the server.")}
      </div>
    );
  }
  const machineLabel = (name: string) => {
    const machine = machines.find((item) => item.name === name);
    return machine?.serial || machine?.address || name;
  };
  return (
    <div className="join-machines-results" role="alert">
      <strong>{t("部分机器没有提交成功", "Some machines were not admitted")}</strong>
      {refused.map((answer) => (
        <span key={answer.name}>
          <b>{machineLabel(answer.name)}</b>：{answer.error}
        </span>
      ))}
    </div>
  );
}

// What the dialog says of its passwords, of a submission that failed, and of the machines RLark answered for.
export function JoinMachinesFeedback({
  machineType,
  machines,
  submission: { problem, actionError, offerCode, answers },
  zh,
  onUseCode,
}: {
  machineType: MachineKindChoice;
  machines: Machine[];
  submission: ReturnType<typeof useJoinMachinesSubmit>;
  zh: boolean;
  onUseCode: () => void;
}) {
  const note = passwordNote(machineType, zh);
  return (
    <>
      {note && (
        <div className="join-machines-note">
          <KeyRound size={15} />
          <span>{note}</span>
        </div>
      )}
      {[problem, actionError].filter(Boolean).map((text) => (
        <div className="join-machines-error" role="alert" key={text}>
          {text}
        </div>
      ))}
      {offerCode && (
        <button type="button" className="secondary-button" onClick={onUseCode}>
          {bilingual(zh)("改用入网码", "Use a join code")}
        </button>
      )}
      <AdmissionAnswers answers={answers} machines={machines} zh={zh} />
    </>
  );
}
