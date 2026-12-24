import type { ReactNode } from "react";
import { X } from "lucide-react";
import { bilingual } from "../i18n";

// The panel that opens at the page's side: what it is about, the button that closes it, and its body.
export function Drawer({
  titleID,
  overlayClass = "",
  className,
  headClass,
  head,
  zh,
  onClose,
  children,
}: {
  // The id of the heading in head, which names the panel.
  titleID: string;
  overlayClass?: string;
  className: string;
  headClass: string;
  head: ReactNode;
  zh: boolean;
  onClose: () => void;
  children: ReactNode;
}) {
  const closeLabel = bilingual(zh)("关闭", "Close");
  return (
    <>
      <div className={`addon-drawer-overlay ${overlayClass}`.trim()} onClick={onClose} />
      <aside
        className={`addon-drawer ${className}`}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleID}
      >
        <div className={`addon-drawer-header ${headClass}`}>
          <div>{head}</div>
          <button
            type="button"
            className="icon-button"
            onClick={onClose}
            aria-label={closeLabel}
            title={closeLabel}
          >
            <X size={16} />
          </button>
        </div>
        {children}
      </aside>
    </>
  );
}
