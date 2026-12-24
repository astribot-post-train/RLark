import type { ReactNode } from "react";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { bilingual, type ZhEn } from "../i18n";

const steps = {
  previous: { by: -1, Icon: ChevronLeft, name: ["上一页", "Previous page"], word: ["上一页", "Previous"] },
  next: { by: 1, Icon: ChevronRight, name: ["下一页", "Next page"], word: ["下一页", "Next"] },
} satisfies Record<string, { by: number; Icon: typeof ChevronLeft; name: ZhEn; word: ZhEn }>;

/** The previous and next buttons of a list, as icons or in words, around what says which page is shown. The first page is 0. */
export function PageSteps({ page, lastPage, inWords = false, buttonClass, zh, onPage, children }: {
  page: number;
  lastPage: number;
  inWords?: boolean;
  buttonClass?: string;
  zh: boolean;
  onPage: (page: number) => void;
  children?: ReactNode;
}) {
  const t = bilingual(zh);
  const button = (step: keyof typeof steps, disabled: boolean) => {
    const { by, Icon, name, word } = steps[step];
    const label = inWords ? undefined : t(...name);
    return (
      <button
        type="button" className={buttonClass} disabled={disabled}
        aria-label={label} title={label} onClick={() => onPage(page + by)}
      >
        {inWords ? t(...word) : <Icon size={14} aria-hidden="true" />}
      </button>
    );
  };
  return (
    <>
      {button("previous", page <= 0)}
      {children}
      {button("next", page >= lastPage)}
    </>
  );
}
