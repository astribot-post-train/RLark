import type { HTMLAttributes, MouseEvent, ReactNode } from "react";
import { bilingual } from "../i18n";

// A dialog over the dimmed page. The props it does not name go to the dialog's element.
export function Modal({
  backdropClass,
  className = "",
  onBackdropPress,
  ...dialog
}: HTMLAttributes<HTMLElement> & {
  backdropClass: string;
  // A press beside the dialog. A dialog that holds typed text leaves it out, so the press does not discard the text.
  onBackdropPress?: () => void;
}) {
  const pressBackdrop = (event: MouseEvent) => {
    if (event.target === event.currentTarget) onBackdropPress?.();
  };
  return (
    <div className={`modal-backdrop ${backdropClass}`} onMouseDown={pressBackdrop}>
      <section className={`modal ${className}`.trim()} role="dialog" aria-modal="true" {...dialog} />
    </div>
  );
}

// A dialog's head: what it is about and the button that closes it.
export function ModalHead({
  className,
  closeClass = "",
  closeIcon = "×",
  pending,
  zh,
  onClose,
  children,
}: {
  className: string;
  closeClass?: string;
  closeIcon?: ReactNode;
  pending?: boolean;
  zh: boolean;
  onClose: () => void;
  children: ReactNode;
}) {
  return (
    <header className={className}>
      {children}
      <button
        type="button"
        className={`icon-button ${closeClass}`.trim()}
        onClick={onClose}
        disabled={pending}
        aria-label={bilingual(zh)("关闭", "Close")}
      >
        {closeIcon}
      </button>
    </header>
  );
}
