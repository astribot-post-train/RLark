import { useEffect, type RefObject } from "react";
import type { UsersRound } from "lucide-react";
import { iamText, type IAMMessage } from "./i18n";

// Pieces the IAM views share: dates, avatars, audit action names, the stat
// strip and the keyboard trap of the dialog and the drawer.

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
