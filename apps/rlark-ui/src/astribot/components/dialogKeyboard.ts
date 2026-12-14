import { useEffect, type KeyboardEvent } from "react";

export function useEscape(onClose: () => void, pending: boolean) {
  useEffect(() => {
    if (pending) return;
    const close = (event: globalThis.KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    document.addEventListener("keydown", close);
    return () => document.removeEventListener("keydown", close);
  }, [onClose, pending]);
}

// Admin pages scroll inside the shell. Restore its previous overflow when the dialog unmounts.
export function useNodeDialog(onClose: () => void, pending: boolean) {
  useEscape(onClose, pending);
  useEffect(() => {
    const scroller = document.querySelector<HTMLElement>(".main-area");
    if (!scroller) return;
    const previous = scroller.style.overflow;
    scroller.style.overflow = "hidden";
    return () => { scroller.style.overflow = previous; };
  }, []);
}

export function trapFocus(event: KeyboardEvent<HTMLElement>) {
  if (event.key !== "Tab") return;
  const candidates = event.currentTarget.querySelectorAll<HTMLElement>(
    "button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), a[href], [tabindex]:not([tabindex='-1'])",
  );
  const visible = [...candidates].filter(element => element.getClientRects().length);
  const first = visible[0];
  const last = visible[visible.length - 1];
  if (document.activeElement === (event.shiftKey ? first : last)) {
    event.preventDefault();
    (event.shiftKey ? last : first).focus();
  }
}
