export const WALL_COLUMNS = 5;
export const WALL_ROWS = 4;
export const WALL_PAGE_SIZE = WALL_COLUMNS * WALL_ROWS;

export type WallFit = {
  videoW: number;
  gridW: number;
};

// The scrollport is the stations page, not the window. The picture is a real
// 16:9 box; leftover content width stays page background.
export function pageScrollport(wall: HTMLElement): HTMLElement {
  return wall.closest<HTMLElement>(".page-content") ?? document.documentElement;
}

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

// Null while the wall has no tile, or the page's filters and footer are not drawn.
export function measureWall(wall: HTMLElement): WallFit | null {
  const grid = wall.querySelector<HTMLElement>(".stations-wall-grid");
  const status = grid?.querySelector<HTMLElement>(".stations-wall-tile footer");
  const filters = wall.closest(".stations-frame")?.querySelector(".stations-fleet-filters");
  const footer = document.querySelector(".platform-footer");
  if (!grid || !status || !filters || !footer) return null;
  const scrollport = pageScrollport(wall);
  const portStyle = getComputedStyle(scrollport);
  const contentBottom = Math.min(footer.getBoundingClientRect().top, scrollport.getBoundingClientRect().bottom);
  const contentTop = Math.max(filters.getBoundingClientRect().bottom, wall.getBoundingClientRect().top);
  const padBottom = Number.parseFloat(portStyle.paddingBottom);
  const gap = Number.parseFloat(getComputedStyle(grid).columnGap);
  const videoW = wallFrameSize({
    contentWidth: scrollport.clientWidth,
    contentHeight: Math.max(0, contentBottom - contentTop - padBottom),
    padX: Number.parseFloat(portStyle.paddingLeft) + Number.parseFloat(portStyle.paddingRight),
    statusH: status.offsetHeight,
    gap,
    columns: WALL_COLUMNS,
    rows: WALL_ROWS,
  });
  return {
    videoW,
    gridW: WALL_COLUMNS * videoW + (WALL_COLUMNS - 1) * gap,
  };
}
