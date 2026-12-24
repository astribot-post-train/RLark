import { useEffect, type ReactNode, type RefObject } from "react";
import { Search, type UsersRound } from "lucide-react";
import { useEscape } from "../components/dialogKeyboard";
import type { IAMUser } from "./api";
import { iamText, type IAMMessage } from "./i18n";

// Pieces the IAM views share: dates, avatars, audit action names, a page's
// heading, its filters, the stat strip and the keyboard of the dialog and the drawer.

export const dateLabel = (value: string | null, zh: boolean) =>
  value
    ? new Intl.DateTimeFormat(zh ? "zh-CN" : "en-GB", { dateStyle: "medium", timeStyle: "short" }).format(new Date(value))
    : "—";

export const initials = (name: string) =>
  name.trim().split(/\s+/).slice(0, 2).map((part) => part[0]?.toUpperCase() ?? "").join("");

// Names the status both in the texts and in the style sheets.
export const userStatus = ({ disabled }: IAMUser) => (disabled ? "disabled" : "active");

// The IAM server's audit actions, in the order of the filter.
export const eventLabels: Record<string, IAMMessage> = {
  login: "login",
  logout: "signOut",
  "user-create": "createUser",
  "user-update": "edit",
  "password-reset": "reset",
  "user-disable": "disable",
  "user-enable": "enable",
  "user-delete": "delete",
  "password-change": "changePassword",
  "revoke-sessions": "revokeSessions",
  authorization: "authorization",
};

export const eventLabel = (zh: boolean, action: string) => (eventLabels[action] ? iamText(zh, eventLabels[action]) : action);

// An account's status: a dot and its name, or, as the profile page shows it, a pill, which may say more than the name.
export function AccountStatus({ zh, user, pill, label = userStatus(user) }: {
  zh: boolean; user: IAMUser; pill?: boolean; label?: IAMMessage;
}) {
  return <span className={`${pill ? "iam-profile-status" : "iam-status"} ${userStatus(user)}`}><i />{iamText(zh, label)}</span>;
}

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
    <div className="iam-stats">
      {items.map(({ label, value, icon: Icon, tone }) => (
        <div className="iam-stat" key={label}>
          <span className={`iam-stat-icon ${tone ?? ""}`}><Icon size={17} /></span>
          <span className="iam-stat-copy"><small>{label}</small><strong>{value}</strong></span>
        </div>
      ))}
    </div>
  );
}

// Moves the focus to the first button (Close) on opening and closes on Escape; `openKey` names what is shown, null when
// nothing is. The surface itself keeps Tab inside with trapFocus.
export function useModalKeyboard(ref: RefObject<HTMLElement | null>, openKey: unknown, onClose: () => void) {
  useEscape(onClose, !openKey);
  useEffect(() => {
    if (openKey) ref.current?.querySelector("button")?.focus();
  }, [ref, openKey]);
}
