import { useEffect, useRef } from "react";
import { createRoot } from "react-dom/client";
import { createPortal } from "react-dom";
import { overlayContainer } from "../../utils/overlayContainer";
import "./confirmDialog.css";

// The page's own question: an embedded browser answers window.confirm "no" without showing it, and window.confirm stops
// the page while it is open. It is a modal dialog, which is above the one it may be asked from (a node's details).
// text is a title, then a blank line, then what the action does.
export function ConfirmDialog({ text, yes, zh, onAnswer }: { text: string; yes: string; zh: boolean; onAnswer: (yes: boolean) => void }) {
  const [title, ...rest] = text.split("\n\n");
  const dialog = useRef<HTMLDialogElement>(null);
  const yesButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    dialog.current!.showModal();
    yesButton.current!.focus();
  }, []);
  return createPortal(
    <dialog ref={dialog} className="modal-backdrop confirm-backdrop" role="alertdialog" aria-label={title} onCancel={() => onAnswer(false)}
      onMouseDown={(event) => event.target === event.currentTarget && onAnswer(false)}>
      <section className="modal confirm-dialog">
        <h2>{title}</h2>
        <p>{rest.join("\n")}</p>
        <div className="confirm-dialog-actions">
          <button type="button" className="secondary-button" onClick={() => onAnswer(false)}>{zh ? "取消" : "Cancel"}</button>
          <button type="button" ref={yesButton} className="primary-button" onClick={() => onAnswer(true)}>{yes}</button>
        </div>
      </section>
    </dialog>,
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
