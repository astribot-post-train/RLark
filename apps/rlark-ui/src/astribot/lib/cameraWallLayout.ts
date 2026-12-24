export const WALL_COLUMNS = 5;
export const WALL_ROWS = 4;
export const WALL_PAGE_SIZE = WALL_COLUMNS * WALL_ROWS;

export type WallFit = {
  videoW: number;
  gridW: number;
};

// What the wall is measured by: itself, its grid and the line under a tile's picture, and what bounds it on the page.
export type WallElements = {
  wall: HTMLElement;
  grid: HTMLElement;
  tileFooter: HTMLElement;
  // What scrolls the wall: the stations page, not the window.
  scrollport: HTMLElement;
  // The page's filters above the wall and the console's footer below it.
  filters: Element;
  pageFooter: Element;
};

// The picture is a real 16:9 box; leftover content width stays page background.
// videoWidth = min(widthFit, heightFit * 16/9), with the grid centered on that width.
function wallFrameSize({
  contentWidth,
  contentHeight,
  padX,
  statusH,
  gap,
  columns,
  rows,
}: {
  contentWidth: number;
  contentHeight: number;
  padX: number;
  statusH: number;
  gap: number;
  columns: number;
  rows: number;
}): number {
  const widthFit = (contentWidth - padX - (columns - 1) * gap) / columns;
  const heightFit = (contentHeight - (rows - 1) * gap) / rows - statusH;
  return Math.max(1, Math.floor(Math.min(widthFit, (Math.max(1, heightFit) * 16) / 9)));
}

export function measureWall({
  wall, grid, tileFooter, scrollport, filters, pageFooter,
}: WallElements): WallFit {
  const portStyle = getComputedStyle(scrollport);
  const contentBottom = Math.min(pageFooter.getBoundingClientRect().top, scrollport.getBoundingClientRect().bottom);
  const contentTop = Math.max(filters.getBoundingClientRect().bottom, wall.getBoundingClientRect().top);
  const padBottom = Number.parseFloat(portStyle.paddingBottom);
  const gap = Number.parseFloat(getComputedStyle(grid).columnGap);
  const videoW = wallFrameSize({
    contentWidth: scrollport.clientWidth,
    contentHeight: Math.max(0, contentBottom - contentTop - padBottom),
    padX: Number.parseFloat(portStyle.paddingLeft) + Number.parseFloat(portStyle.paddingRight),
    statusH: tileFooter.offsetHeight,
    gap,
    columns: WALL_COLUMNS,
    rows: WALL_ROWS,
  });
  return {
    videoW,
    gridW: WALL_COLUMNS * videoW + (WALL_COLUMNS - 1) * gap,
  };
}
