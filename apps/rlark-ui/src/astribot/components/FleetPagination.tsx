import { PageSteps } from "./PageSteps";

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
  const { frame, button } = looks[look];
  return (
    <div className={frame}>
      <PageSteps
        page={page - 1}
        lastPage={pageCount - 1}
        inWords={look === "words"}
        buttonClass={button}
        zh={zh}
        onPage={(index) => onPage(index + 1)}
      >
        <span aria-live="polite">
          {page} / {pageCount}
        </span>
      </PageSteps>
    </div>
  );
}
