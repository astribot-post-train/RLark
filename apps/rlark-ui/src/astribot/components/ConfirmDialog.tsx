import { useEffect, useRef, useSyncExternalStore } from "react";
import { createRoot } from "react-dom/client";
import { createPortal } from "react-dom";
import { overlayContainer } from "../../utils/overlayContainer";
import { bilingual } from "../i18n";
import "./confirmDialog.css";

let confirmHost: HTMLElement | null = null;
const hostListeners = new Set<() => void>();
const setConfirmHost = (host: HTMLElement | null) => {
  confirmHost = host;
  hostListeners.forEach((listener) => listener());
};
const subscribeHost = (listener: () => void) => {
  hostListeners.add(listener);
  return () => {
    hostListeners.delete(listener);
  };
};

// Where a page puts its stop button while a question is open: the modal dialog makes everything outside it inert.
export const useConfirmHost = () =>
  useSyncExternalStore(subscribeHost, () => confirmHost);

// The page's own question: an embedded browser answers window.confirm "no" without showing it, and window.confirm stops
// the page while it is open. It is a modal dialog, which is above the one it may be asked from (a node's details).
// text is a title, then a blank line, then what the action does. The focus is on the action, or with focusCancel on 取消.
export function ConfirmDialog({
  text,
  yes,
  zh,
  focusCancel = false,
  onAnswer,
}: {
  text: string;
  yes: string;
  zh: boolean;
  focusCancel?: boolean;
  onAnswer: (yes: boolean) => void;
}) {
  const [title, ...rest] = text.split("\n\n");
  const dialog = useRef<HTMLDialogElement>(null);
  const focused = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    dialog.current!.showModal();
    focused.current!.focus();
  }, []);
  return createPortal(
    <dialog
      ref={dialog}
      className="modal-backdrop confirm-backdrop"
      role="alertdialog"
      aria-label={title}
      onCancel={() => onAnswer(false)}
      onMouseDown={(event) =>
        event.target === event.currentTarget && onAnswer(false)
      }
    >
      <section className="modal confirm-dialog">
        <h2>{title}</h2>
        <p>{rest.join("\n")}</p>
        <div ref={setConfirmHost} className="confirm-dialog-stop" />
        <div className="confirm-dialog-actions">
          <button
            type="button"
            ref={focusCancel ? focused : undefined}
            className="secondary-button"
            onClick={() => onAnswer(false)}
          >
            {bilingual(zh)("取消", "Cancel")}
          </button>
          <button
            type="button"
            ref={focusCancel ? undefined : focused}
            className="primary-button"
            onClick={() => onAnswer(true)}
          >
            {yes}
          </button>
        </div>
      </section>
    </dialog>,
    overlayContainer(),
  );
}

// The same question from code that is no component: a hook's request, a page's handler.
export function confirmInPage(
  text: string,
  yes: string,
  zh: boolean,
  focusCancel = false,
): Promise<boolean> {
  return new Promise((resolve) => {
    const root = createRoot(document.createElement("div"));
    root.render(
      <ConfirmDialog
        text={text}
        yes={yes}
        zh={zh}
        focusCancel={focusCancel}
        onAnswer={(answer) => {
          root.unmount();
          resolve(answer);
        }}
      />,
    );
  });
}
