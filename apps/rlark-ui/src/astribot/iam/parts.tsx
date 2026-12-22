import { useEffect, type ReactNode, type RefObject } from "react";
import { Search, type UsersRound } from "lucide-react";
import { iamText, type IAMMessage } from "./i18n";

// Pieces the IAM views share: dates, avatars, audit action names, a page's
// heading, its filters, the stat strip and the keyboard trap of the dialog and the drawer.

export const dateLabel = (value: string | null, zh: boolean) =>
  value && !Number.isNaN(Date.parse(value))
    ? new Intl.DateTimeFormat(zh ? "zh-CN" : "en-GB", { dateStyle: "medium", timeStyle: "short" }).format(new Date(value))
    : "—";

export const initials = (name: string) =>
  name.trim().split(/\s+/).slice(0, 2).map((part) => part[0]?.toUpperCase() ?? "").join("");

export const eventLabels: Record<string, IAMMessage> = {
  login: "login", logout: "logout", create: "createUser", edit: "edit", reset: "reset", disable: "disable", enable: "enable", delete: "delete", password: "changePassword", revokeSessions: "revokeSessions",
  authorization: "authorization",
};

export const eventLabel = (zh: boolean, action: string) => (eventLabels[action] ? iamText(zh, eventLabels[action]) : action);

export function PageHeading({ eyebrow, title, description, children }: {
  eyebrow: string; title: string; description: ReactNode; children?: ReactNode;
}) {
  return (
    <div className="iam-page-heading">
      <div><span className="iam-eyebrow">{eyebrow}</span><h1>{title}</h1><p>{description}</p></div>
      {children}
    </div>
  );
}

export function SearchField({ label, value, onChange }: { label: string; value: string; onChange: (value: string) => void }) {
  return (
    <label className="iam-search">
      <Search size={17} />
      <span className="iam-visually-hidden">{label}</span>
      <input type="search" value={value} onChange={(event) => onChange(event.target.value)} placeholder={label} />
    </label>
  );
}

// A filter of a list: "" is the choice named all, options are the others with their text.
export function FilterSelect<Value extends string>({ label, all, value, options, onChange }: {
  label: string; all: string; value: Value | ""; options: Array<[value: Value, text: string]>;
  onChange: (value: Value | "") => void;
}) {
  return (
    <label className="iam-filter">
      <span>{label}</span>
      <select value={value} onChange={(event) => onChange(event.target.value as Value | "")}>
        <option value="">{all}</option>
        {options.map(([option, text]) => <option key={option} value={option}>{text}</option>)}
      </select>
    </label>
  );
}

export function Stats({ items }: { items: Array<{ label: string; value: number | string; icon: typeof UsersRound; tone?: string }> }) {
  return (
    <div className="iam-stats">{items.map(({ label, value, icon: Icon, tone }) => <div className="iam-stat" key={label}>
      <span className={`iam-stat-icon ${tone ?? ""}`}><Icon size={17} /></span><span className="iam-stat-copy"><small>{label}</small><strong>{value}</strong></span>
    </div>)}</div>
  );
}

// While open, focus starts inside, Tab cycles within and Escape closes.
export function useFocusTrap(ref: RefObject<HTMLElement | null>, activeKey: unknown, onClose: () => void) {
  useEffect(() => {
    if (!activeKey) return;
    const focusable = () => [...(ref.current?.querySelectorAll<HTMLElement>("button:not(:disabled), input:not(:disabled), select:not(:disabled), [tabindex='0']") ?? [])]
      .filter((node) => !node.hasAttribute("hidden"));
    focusable()[0]?.focus();
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        onClose();
      }
      if (event.key !== "Tab") return;
      const nodes = focusable();
      const first = nodes[0];
      const last = nodes[nodes.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
    // onClose is a fresh closure each render; the trap follows `activeKey` only.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeKey]);
}
