import type { KeyboardEvent } from "react";

// The keys of a role=tablist: the arrows, Home and End focus another of its tabs and choose it.
export function onTabKeyDown(event: KeyboardEvent<HTMLButtonElement>) {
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
