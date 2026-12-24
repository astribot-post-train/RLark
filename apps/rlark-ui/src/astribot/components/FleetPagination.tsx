import { ChevronLeft, ChevronRight } from "lucide-react";
import { bilingual } from "../i18n";

const looks = {
  icons: { frame: "stations-pagination", button: "secondary-button" },
  words: { frame: "netobs-pagination", button: "netobs-btn" },
};

export function FleetPagination({
  page,
  pageCount,
  look = "icons",
  zh,
  onPage,
}: {
  page: number;
  pageCount: number;
  // What the two buttons show; words is the look of the network pages.
  look?: keyof typeof looks;
  zh: boolean;
  onPage: (page: number) => void;
}) {
  const t = bilingual(zh);
  const { frame, button } = looks[look];
  return (
    <div className={frame}>
      <button
        type="button"
        className={button}
        disabled={page <= 1}
        onClick={() => onPage(page - 1)}
        aria-label={t("上一页", "Previous page")}
        title={t("上一页", "Previous page")}
      >
        {look === "words" ? t("上一页", "Previous") : <ChevronLeft size={14} aria-hidden="true" />}
      </button>
      <span aria-live="polite">
        {page} / {pageCount}
      </span>
      <button
        type="button"
        className={button}
        disabled={page >= pageCount}
        onClick={() => onPage(page + 1)}
        aria-label={t("下一页", "Next page")}
        title={t("下一页", "Next page")}
      >
        {look === "words" ? t("下一页", "Next") : <ChevronRight size={14} aria-hidden="true" />}
      </button>
    </div>
  );
}
