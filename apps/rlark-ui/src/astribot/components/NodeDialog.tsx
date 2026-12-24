import type { MouseEvent, ReactNode } from "react";
import { createPortal } from "react-dom";
import { X } from "lucide-react";
import { overlayContainer } from "../../utils/overlayContainer";
import { bilingual } from "../i18n";
import { trapFocus, useNodeDialog } from "./dialogKeyboard";

// The dialog in which a machine joins or a node is removed: its frame and its head. While pending it cannot be closed.
export function NodeDialog({
  name, icon, eyebrow, title, subtitle, description, pending, busy = pending, backdropCloses = false, zh, onClose,
  children,
}: {
  // Begins the ids and the classes of its parts, which its own stylesheet names.
  name: "join-machines" | "remove-node";
  icon: ReactNode;
  eyebrow: string;
  title: ReactNode;
  subtitle?: ReactNode;
  description: ReactNode;
  pending: boolean;
  // Whether it is still reading or sending.
  busy?: boolean;
  // Whether a press beside the dialog closes it; one that holds typed text does not.
  backdropCloses?: boolean;
  zh: boolean;
  onClose: () => void;
  children: ReactNode;
}) {
  useNodeDialog(onClose, pending);
  const pressBackdrop = (event: MouseEvent) => {
    if (backdropCloses && event.target === event.currentTarget && !pending) onClose();
  };
  return createPortal(
    <div className={`modal-backdrop ${name}-backdrop`} onMouseDown={pressBackdrop}>
      <section
        className={`modal astribot-node-dialog ${name}-modal`}
        role="dialog"
        aria-modal="true"
        aria-labelledby={`${name}-title`}
        aria-describedby={`${name}-description`}
        aria-busy={busy}
        onKeyDown={trapFocus}
      >
        <header className={`astribot-node-dialog-head ${name}-head`}>
          <span className={`astribot-node-dialog-icon ${name}-icon`}>{icon}</span>
          <div className={`astribot-node-dialog-heading ${name}-heading`}>
            <span className="eyebrow">{eyebrow}</span>
            <h2 id={`${name}-title`}>{title}</h2>
            {subtitle}
            <p id={`${name}-description`}>{description}</p>
          </div>
          <button
            type="button"
            className="icon-button"
            onClick={onClose}
            disabled={pending}
            aria-label={bilingual(zh)("关闭", "Close")}
          >
            <X size={17} />
          </button>
        </header>
        {children}
      </section>
    </div>,
    overlayContainer(),
  );
}
