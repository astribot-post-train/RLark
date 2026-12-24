import { useEffect, useRef, type ReactNode, type Ref } from "react";
import { useModalDialog } from "../components/useModalDialog";

// The one open station, in a native modal: the tiles and rows stay exactly where they are while the detail owns
// the top layer. The shell provides the dialog element, the close button and a host slot for the power toast,
// which portals here so the fixed page toast is not hidden behind the modal. Escape and the close event both
// land on onClose; focus lands on the panel title first and returns to the expander through the page.
export function StationDetailDialog({ labelledBy, toastHost, onClose, children }: {
  labelledBy: string;
  toastHost?: Ref<HTMLDivElement>;
  onClose: () => void;
  children: ReactNode;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useModalDialog(dialog, onClose);

  useEffect(() => {
    const element = dialog.current!;
    // Focus the panel title after showModal so it can receive focus inside the top layer.
    element.querySelector<HTMLElement>("[data-detail-title]")?.focus({ preventScroll: true });
    // A child camera zoom dialog owns Escape while it is open: swallow this dialog's cancel so one key press
    // closes exactly one layer.
    const cancel = (event: Event) => {
      if (document.querySelector(".station-camera-dialog[open]")) event.preventDefault();
    };
    element.addEventListener("cancel", cancel);
    return () => element.removeEventListener("cancel", cancel);
  }, []);

  return <dialog ref={dialog} className="station-detail-dialog" aria-labelledby={labelledBy}>
    {children}
    <div ref={toastHost} className="station-toast-host" aria-live="polite" />
  </dialog>;
}
