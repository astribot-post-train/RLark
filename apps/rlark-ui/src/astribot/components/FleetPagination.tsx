import { ChevronLeft, ChevronRight } from "lucide-react";
import { bilingual } from "../i18n";

export function FleetPagination({
  page,
  pageCount,
  zh,
  onPage,
}: {
  page: number;
  pageCount: number;
  zh: boolean;
  onPage: (page: number) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="stations-pagination">
      <button
        type="button"
        className="secondary-button"
        disabled={page <= 1}
        onClick={() => onPage(page - 1)}
        aria-label={t("上一页", "Previous page")}
        title={t("上一页", "Previous page")}
      >
        <ChevronLeft size={14} aria-hidden="true" />
      </button>
      <span aria-live="polite">
        {page} / {pageCount}
      </span>
      <button
        type="button"
        className="secondary-button"
        disabled={page >= pageCount}
        onClick={() => onPage(page + 1)}
        aria-label={t("下一页", "Next page")}
        title={t("下一页", "Next page")}
      >
        <ChevronRight size={14} aria-hidden="true" />
      </button>
    </div>
  );
}
