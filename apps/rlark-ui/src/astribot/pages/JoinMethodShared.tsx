import { useEffect, useRef, type ReactNode } from "react";
import { Check, ChevronDown, SlidersHorizontal, TerminalSquare } from "lucide-react";
import { formatChinaDateTime } from "../../utils/time.js";
import { CopyButton } from "../components/CopyButton";
import { OptionSelect } from "../components/OptionSelect";
import { StatusPill } from "../components/StatusPill";
import { bilingual } from "../i18n";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import "./IssuedJoinCode.css";

export type JoinMethod = "machines" | "ssh" | "code";

const ttlOptions = [
  { seconds: 7200, zh: "2 小时", en: "2 hours" },
  { seconds: 86400, zh: "24 小时", en: "24 hours" },
  { seconds: 604800, zh: "7 天", en: "7 days" },
];

export function JoinCodeTTL({
  seconds,
  zh,
  onChange,
}: {
  seconds: number;
  zh: boolean;
  onChange: (seconds: number) => void;
}) {
  const t = bilingual(zh);
  return (
    <label>
      {t("入网码有效期", "Code valid for")}
      <OptionSelect
        value={String(seconds)}
        options={ttlOptions.map((option) => [String(option.seconds), t(option.zh, option.en)])}
        onChange={(value) => onChange(Number(value))}
      />
    </label>
  );
}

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
  const t = bilingual(zh);
  const node = issued.admission.node_name;
  const expires = formatChinaDateTime(issued.admission.expires_at);
  return (
    <Result
      title={t(`${node} 的入网码`, `Join code for ${node}`)}
      note={t(`有效至 ${expires}，用过一次即失效`, `Valid until ${expires}, for one machine`)}
    >
      <div className="cert-error join-code-once" role="note">
        {t(
          "入网码和命令只显示这一次，离开本页就看不到了；丢了就在入网记录里重发。",
          "The code and the command are shown this once. If they are lost, reissue from the admission records.",
        )}
      </div>
      <p className="join-code-wait">
        <StatusPill tone="status-pending">
          {t("等待机器使用入网码", "Waiting for the machine to use the code")}
        </StatusPill>
        <small>
          {t(
            "机器执行命令后，入网操作会出现在下面的列表。",
            "The join appears in the operations section below after the machine runs the command.",
          )}
        </small>
      </p>
      <Block
        zh={zh}
        title={t(`在 ${node} 上以有 sudo 权限的用户执行`, `Run on ${node} as a user with sudo`)}
        value={issued.command}
      />
      <Block zh={zh} title={t("入网码", "Join code")} value={issued.code} />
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
        <strong>{bilingual(zh)("高级设置", "Advanced settings")}</strong>
        <small>{hint}</small>
      </span>
      <ChevronDown className="astribot-disclosure-chevron" size={16} aria-hidden="true" />
    </summary>
  );
}

// One way to join: what it is for, its form beside its guide, and the records of it.
export function MethodPanel({
  title,
  description,
  records,
  children,
}: {
  title: string;
  description: string;
  records?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="join-method-panel astribot-panel-card">
      <header className="astribot-panel-head join-method-head">
        <div>
          <h3>{title}</h3>
          <p>{description}</p>
        </div>
      </header>
      <div className="join-method-body">
        <div className="join-method-layout">{children}</div>
        {records}
      </div>
    </section>
  );
}

export function MethodRecords({
  title,
  count,
  zh,
  children,
}: {
  title: string;
  count: number;
  zh: boolean;
  children: ReactNode;
}) {
  return (
    <section className="join-method-records">
      <header className="join-method-records-head">
        <h4>{title}</h4>
        <span>{bilingual(zh)(`${count} 条记录`, `${count} records`)}</span>
      </header>
      {children}
    </section>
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
  const t = bilingual(zh);
  return (
    <aside className="join-method-side">
      <section className="join-method-side-card">
        <h4>{t("入网流程", "Join flow")}</h4>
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
        <h4>{t("说明", "Notes")}</h4>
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
