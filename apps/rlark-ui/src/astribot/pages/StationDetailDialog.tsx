import { useEffect, useRef, type MouseEvent, type ReactNode, type Ref, type SyntheticEvent } from "react";
import { useModalDialog } from "../components/useModalDialog";

// The one open station, rendered as a right-hand slide-over native modal drawer: tiles and rows stay in place
// while the detail owns the top layer. Escape, backdrop click, and the close event all land on onClose; focus
// lands on the panel title first and returns to the expander through the page.
export function StationDetailDialog({ labelledBy, covered, toastHost, onClose, children }: {
  labelledBy: string;
  // Whether another dialog, a camera shown large, lies over this one.
  covered: boolean;
  toastHost?: Ref<HTMLDivElement>;
  onClose: () => void;
  children: ReactNode;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useModalDialog(dialog, onClose);

  useEffect(() => {
    // Focus the panel title after showModal so it can receive focus inside the top layer.
    dialog.current!.querySelector<HTMLElement>("[data-detail-title]")?.focus({ preventScroll: true });
  }, []);

  // The covering dialog owns Escape: swallow this dialog's cancel so one key press closes exactly one layer.
  const cancel = (event: SyntheticEvent) => {
    if (covered) event.preventDefault();
  };

  const onBackdropClick = (event: MouseEvent<HTMLDialogElement>) => {
    if (covered) return;
    if (event.target === dialog.current) onClose();
  };

  return (
    <dialog
      ref={dialog}
      className="station-detail-dialog"
      aria-labelledby={labelledBy}
      onCancel={cancel}
      onClick={onBackdropClick}
    >
      {children}
      <div ref={toastHost} className="station-toast-host" aria-live="polite" />
    </dialog>
  );
}
