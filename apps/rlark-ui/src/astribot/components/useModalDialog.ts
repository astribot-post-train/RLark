import { useEffect, useRef, type RefObject } from "react";

// Opens the native dialog once, and tells the page when it closes, by its button or by Escape.
export function useModalDialog(dialog: RefObject<HTMLDialogElement | null>, onDismiss: () => void) {
  const dismiss = useRef(onDismiss);
  dismiss.current = onDismiss;
  useEffect(() => {
    const element = dialog.current!;
    if (!element.open) element.showModal();
    const closed = () => dismiss.current();
    element.addEventListener("close", closed);
    // Closing in cleanup would fire a close event during StrictMode's effect replay.
    return () => element.removeEventListener("close", closed);
  }, [dialog]);
}
