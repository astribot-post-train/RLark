import { useEffect, useRef, type ReactNode } from "react";
import { Check, ChevronDown, SlidersHorizontal, TerminalSquare } from "lucide-react";
import { CopyButton } from "../components/CopyButton";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";

export type JoinMethod = "machines" | "ssh" | "code";

export const ttlOptions = [
  { seconds: 7200, zh: "2 小时", en: "2 hours" },
  { seconds: 86400, zh: "24 小时", en: "24 hours" },
  { seconds: 604800, zh: "7 天", en: "7 days" },
];

function Result({ title, note, children }: { title: string; note: string; children: ReactNode }) {
  const shown = useRef<HTMLElement>(null);
  useEffect(() => {
    shown.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
  }, []);
  return (
    <section ref={shown} className="join-node-result" aria-live="polite">
      <div className="join-node-result-header">
        <div>
          <Check size={18} />
          <strong>{title}</strong>
        </div>
        <small>{note}</small>
      </div>
      {children}
    </section>
  );
}

function Block({ title, value, zh }: { title: string; value: string; zh: boolean }) {
  return (
    <div className="join-node-block">
      <div className="join-node-block-head">
        <div>
          <TerminalSquare size={16} />
          <strong>{title}</strong>
        </div>
        <CopyButton value={value} zh={zh} />
      </div>
      <pre>{value}</pre>
    </div>
  );
}

export function IssuedJoinCode({ issued, zh }: { issued: IssuedNodeAdmission; zh: boolean }) {
  return (
    <Result
      title={zh ? `${issued.admission.node_name} 的入网码` : `Join code for ${issued.admission.node_name}`}
      note={
        zh
          ? `有效至 ${new Date(issued.admission.expires_at).toLocaleString()}，用过一次即失效`
          : `Valid until ${new Date(issued.admission.expires_at).toLocaleString()}, for one machine`
      }
    >
      <div className="cert-error join-code-once" role="note">
        {zh
          ? "入网码和命令只显示这一次，离开本页就看不到了；丢了就在入网记录里重发。"
          : "The code and the command are shown this once. If they are lost, reissue from the admission records."}
      </div>
      <p className="join-code-wait">
        <span className="status status-pending">
          <i />
          {zh ? "等待机器使用入网码" : "Waiting for the machine to use the code"}
        </span>
        <small>
          {zh
            ? "机器执行命令后，入网操作会出现在下面的列表。"
            : "The join appears in the operations section below after the machine runs the command."}
        </small>
      </p>
      <Block
        zh={zh}
        title={
          zh
            ? `在 ${issued.admission.node_name} 上以有 sudo 权限的用户执行`
            : `Run on ${issued.admission.node_name} as a user with sudo`
        }
        value={issued.command}
      />
      <Block zh={zh} title={zh ? "入网码" : "Join code"} value={issued.code} />
    </Result>
  );
}

export function JoinAdvancedSummary({ zh, hint }: { zh: boolean; hint: string }) {
  return (
    <summary>
      <span className="join-advanced-icon">
        <SlidersHorizontal size={16} aria-hidden="true" />
      </span>
      <span className="join-advanced-heading">
        <strong>{zh ? "高级设置" : "Advanced settings"}</strong>
        <small>{hint}</small>
      </span>
      <ChevronDown className="astribot-disclosure-chevron" size={16} aria-hidden="true" />
    </summary>
  );
}

export function MethodGuide({
  zh,
  steps,
  notes,
}: {
  zh: boolean;
  steps: string[];
  notes: Array<{ icon: ReactNode; text: string }>;
}) {
  return (
    <aside className="join-method-side">
      <section className="join-method-side-card">
        <h4>{zh ? "入网流程" : "Join flow"}</h4>
        <ol className="join-method-steps">
          {steps.map((step, index) => (
            <li key={index}>
              <b>{index + 1}</b>
              <span>{step}</span>
            </li>
          ))}
        </ol>
      </section>
      <section className="join-method-side-card">
        <h4>{zh ? "说明" : "Notes"}</h4>
        {notes.map((note, index) => (
          <span className="join-method-note" key={index}>
            {note.icon}
            {note.text}
          </span>
        ))}
      </section>
    </aside>
  );
}
