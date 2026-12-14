import { useState } from "react";
import { Check, Copy as CopyIcon } from "lucide-react";
import { copyText } from "../../utils/clipboard.js";
import { bilingual } from "../i18n.js";

// The copy button of our own pages: a text button that says "Copied" for a
// moment, or with iconOnly an icon that turns into a check.
export function CopyButton({
  value,
  zh,
  label,
  className,
  iconOnly = false,
}: {
  value: string;
  zh: boolean;
  label?: string;
  className?: string;
  iconOnly?: boolean;
}) {
  const t = bilingual(zh);
  const text = label ?? t("复制", "Copy");
  const [copied, setCopied] = useState(false);
  const shown = copied ? t("已复制", "Copied") : text;
  return (
    <button
      type="button"
      className={
        className ??
        (iconOnly
          ? `icon-button${copied ? " copy-confirmed" : ""}`
          : "secondary-button")
      }
      aria-label={iconOnly ? text : undefined}
      title={iconOnly ? shown : undefined}
      onClick={(event) => {
        event.stopPropagation();
        void copyText(value).then((ok) => {
          setCopied(ok);
          if (ok) window.setTimeout(() => setCopied(false), 1500);
        });
      }}
    >
      {iconOnly ? copied ? <Check size={14} /> : <CopyIcon size={14} /> : shown}
    </button>
  );
}
