import type { KeyboardEvent } from "react";

// The arrows, Home and End focus another tab of the list and choose it.
function onTabKeyDown(event: KeyboardEvent<HTMLButtonElement>) {
  const tabs = [...event.currentTarget.parentElement!.querySelectorAll<HTMLButtonElement>("[role=tab]")];
  const index = tabs.indexOf(event.currentTarget);
  const targets: Record<string, number> = {
    ArrowRight: (index + 1) % tabs.length,
    ArrowLeft: (index + tabs.length - 1) % tabs.length,
    Home: 0,
    End: tabs.length - 1,
  };
  if (!(event.key in targets)) return;
  event.preventDefault();
  const tab = tabs[targets[event.key]];
  tab.focus();
  tab.click();
}

// A tab of a role=tablist. Tab reaches only the active one; the keys move between them. panelID is absent while the
// tab's panel is not on the page.
export function tabProps({ id, panelID, active, onSelect }: {
  id: string;
  panelID?: string;
  active: boolean;
  onSelect: () => void;
}) {
  return {
    type: "button",
    role: "tab",
    id,
    "aria-selected": active,
    "aria-controls": panelID,
    tabIndex: active ? 0 : -1,
    onClick: onSelect,
    onKeyDown: onTabKeyDown,
  } as const;
}
