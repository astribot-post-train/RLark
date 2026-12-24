import { PageSteps } from "./PageSteps";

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
  return (
    <div className="stations-pagination">
      <PageSteps
        page={page - 1} lastPage={pageCount - 1} buttonClass="secondary-button" zh={zh}
        onPage={(index) => onPage(index + 1)}
      >
        <span aria-live="polite">
          {page} / {pageCount}
        </span>
      </PageSteps>
    </div>
  );
}
