import type { ReactNode } from "react";
import { X } from "lucide-react";
import { bilingual } from "../i18n";
import { useEscape } from "./dialogKeyboard";

// A panel over the right side of the page, closed by its button, by Escape or by a click beside it. heading holds the
// element with titleID, which names the panel.
export function Drawer({ className, headerClassName, overlayClassName = "", titleID, heading, zh, onClose, children }: {
  className: string;
  headerClassName: string;
  overlayClassName?: string;
  titleID: string;
  heading: ReactNode;
  zh: boolean;
  onClose: () => void;
  children: ReactNode;
}) {
  const close = bilingual(zh)("关闭", "Close");
  useEscape(onClose, false);
  return (
    <>
      <div className={`addon-drawer-overlay ${overlayClassName}`.trim()} onClick={onClose} />
      <aside className={`addon-drawer ${className}`} role="dialog" aria-modal="true" aria-labelledby={titleID}>
        <div className={`addon-drawer-header ${headerClassName}`}>
          <div>{heading}</div>
          <button type="button" className="icon-button" aria-label={close} title={close} onClick={onClose}>
            <X size={16} />
          </button>
        </div>
        {children}
      </aside>
    </>
  );
}
