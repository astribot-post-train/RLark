import { useEffect } from "react";
import { createRoot } from "react-dom/client";
import { createPortal } from "react-dom";
import { overlayContainer } from "../../utils/overlayContainer";
import "./confirmDialog.css";

// The page's own question: an embedded browser answers window.confirm "no" without showing it, and window.confirm stops
// the page while it is open. text is a title, then a blank line, then what the action does.
export function ConfirmDialog({ text, yes, zh, onAnswer }: { text: string; yes: string; zh: boolean; onAnswer: (yes: boolean) => void }) {
  const [title, ...rest] = text.split("\n\n");
  useEffect(() => {
    const closeOnEscape = (event: KeyboardEvent) => { if (event.key === "Escape") onAnswer(false); };
    document.addEventListener("keydown", closeOnEscape);
    return () => document.removeEventListener("keydown", closeOnEscape);
  }, [onAnswer]);
  return createPortal(
    <div className="modal-backdrop" onMouseDown={(event) => event.target === event.currentTarget && onAnswer(false)}>
      <section className="modal confirm-dialog" role="alertdialog" aria-modal="true" aria-label={title}>
        <h2>{title}</h2>
        <p>{rest.join("\n")}</p>
        <div className="confirm-dialog-actions">
          <button type="button" className="secondary-button" onClick={() => onAnswer(false)}>{zh ? "取消" : "Cancel"}</button>
          <button type="button" className="primary-button" autoFocus onClick={() => onAnswer(true)}>{yes}</button>
        </div>
      </section>
    </div>,
    overlayContainer(),
  );
}

// The same question from code that is no component: a hook's request, a page's handler.
export function confirmInPage(text: string, yes: string, zh: boolean): Promise<boolean> {
  return new Promise((resolve) => {
    const root = createRoot(document.createElement("div"));
    root.render(<ConfirmDialog text={text} yes={yes} zh={zh} onAnswer={(answer) => { root.unmount(); resolve(answer); }} />);
  });
}
