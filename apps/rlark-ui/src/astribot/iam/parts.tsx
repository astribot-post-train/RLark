import { useEffect, type RefObject } from "react";
import type { UsersRound } from "lucide-react";
import { useEscape } from "../components/dialogKeyboard";
import { iamText, type IAMMessage } from "./i18n";

// Pieces the IAM views share: dates, avatars, audit action names, the stat
// strip and the keyboard of the dialog and the drawer.

export const dateLabel = (value: string | null, zh: boolean) =>
  value && !Number.isNaN(Date.parse(value))
    ? new Intl.DateTimeFormat(zh ? "zh-CN" : "en-GB", { dateStyle: "medium", timeStyle: "short" }).format(new Date(value))
    : "—";

export const initials = (name: string) =>
  name.trim().split(/\s+/).slice(0, 2).map((part) => part[0]?.toUpperCase() ?? "").join("");

export const eventLabels: Record<string, IAMMessage> = {
  login: "login",
  logout: "logout",
  create: "createUser",
  edit: "edit",
  reset: "reset",
  disable: "disable",
  enable: "enable",
  delete: "delete",
  password: "changePassword",
  revokeSessions: "revokeSessions",
  authorization: "authorization",
};

export const eventLabel = (zh: boolean, action: string) => (eventLabels[action] ? iamText(zh, eventLabels[action]) : action);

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
