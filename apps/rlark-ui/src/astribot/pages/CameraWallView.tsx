import { useLayoutEffect, useRef, useState } from "react";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import {
  cameraCells,
  publishedCameras,
  type CameraCell,
  type CameraFps,
  type CameraMediaClient,
  type CameraView,
} from "../lib/cameras";
import type { FleetStation, StationFleetMeta } from "../lib/stationFleet";
import {
  stationPhase,
  stationPhaseLabel,
  stationStatusClass,
} from "../lib/stationDisplay";
import { CameraWall } from "./StationCard";
import { fleetAlertLabel, fleetKey } from "./StationsTableView";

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
      <button
        type="button"
        className="secondary-button"
        disabled={page <= 1}
        onClick={() => onPage(page - 1)}
        aria-label={zh ? "上一页" : "Previous page"}
        title={zh ? "上一页" : "Previous page"}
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
        aria-label={zh ? "下一页" : "Next page"}
        title={zh ? "下一页" : "Next page"}
      >
        <ChevronRight size={14} aria-hidden="true" />
      </button>
    </div>
  );
}

type WallFit = {
  videoW: number;
  gridW: number;
  fits: boolean;
};

// The scrollport is the stations page, not the window. The picture is a real
// 16:9 box; leftover content width stays page background.
function pageScrollport(wall: HTMLElement): HTMLElement {
  return wall.closest<HTMLElement>(".page-content") ?? document.documentElement;
}

export const WALL_COLUMNS = 5;
export const WALL_ROWS = 4;
export const WALL_PAGE_SIZE = WALL_COLUMNS * WALL_ROWS;

// videoWidth = min(widthFit, heightFit * 16/9), with the grid centered on that width.
function wallFrameSize(input: {
  contentWidth: number;
  contentHeight: number;
  padX: number;
  statusH: number;
  gap: number;
  columns: number;
  rows: number;
}): number {
  const { contentWidth, contentHeight, padX, statusH, gap, columns, rows } =
    input;
  const widthFit = (contentWidth - padX - (columns - 1) * gap) / columns;
  const heightFit = (contentHeight - (rows - 1) * gap) / rows - statusH;
  let videoW = Math.floor(
    Math.min(widthFit, (Math.max(1, heightFit) * 16) / 9),
  );
  const innerW = contentWidth - padX;
  const fitsFrame = (width: number) => {
    const pictureH = (width * 9) / 16;
    const gridH = rows * (pictureH + statusH) + (rows - 1) * gap;
    const gridW = columns * width + (columns - 1) * gap;
    return gridH <= contentHeight + 0.5 && gridW <= innerW + 0.5;
  };
  while (videoW > 1 && !fitsFrame(videoW)) videoW -= 1;
  return Math.max(1, videoW);
}

function measureWall(wall: HTMLElement): WallFit | null {
  const grid = wall.querySelector<HTMLElement>(".stations-wall-grid");
  if (!grid) return null;
  const scrollport = pageScrollport(wall);
  const frame = wall.closest<HTMLElement>(".stations-frame");
  const filters = frame?.querySelector<HTMLElement>(".stations-fleet-filters");
  const footer = document.querySelector<HTMLElement>(".platform-footer");
  if (!filters || !footer) return null;
  const portRect = scrollport.getBoundingClientRect();
  const portStyle = getComputedStyle(scrollport);
  const padLeft = Number.parseFloat(portStyle.paddingLeft) || 0;
  const padRight = Number.parseFloat(portStyle.paddingRight) || 0;
  const padBottom = Number.parseFloat(portStyle.paddingBottom) || 0;
  const contentBottom = Math.min(
    footer.getBoundingClientRect().top,
    portRect.bottom,
  );
  const contentTop = Math.max(
    filters.getBoundingClientRect().bottom,
    wall.getBoundingClientRect().top,
  );
  const contentHeight = Math.max(0, contentBottom - contentTop - padBottom);
  const contentWidth = scrollport.clientWidth;
  const status = grid.querySelector<HTMLElement>(".stations-wall-tile footer");
  const statusH = status?.offsetHeight || 22;
  const gridStyle = getComputedStyle(grid);
  const gap = Number.parseFloat(gridStyle.columnGap || gridStyle.gap) || 10;
  const videoW = wallFrameSize({
    contentWidth,
    contentHeight,
    padX: padLeft + padRight,
    statusH,
    gap,
    columns: WALL_COLUMNS,
    rows: WALL_ROWS,
  });
  return {
    videoW,
    gridW: WALL_COLUMNS * videoW + (WALL_COLUMNS - 1) * gap,
    fits: (videoW * 9) / 16 >= 56,
  };
}

// What another page (the guest operator page) changes about the wall: no WHEP, its own way to fetch frames, and
// which cameras each tile shows.
type WallMedia = {
  allowWhep?: boolean;
  mediaClient?: CameraMediaClient;
  cellsFor?: (item: FleetStation) => CameraCell[];
  // The guest page passes false: its upstream serves JPEG snapshots, not the administrator's camera WebSocket.
  liveEnabled?: boolean;
};

function WallTile({
  item,
  meta,
  zh,
  fps,
  onPreview,
  allowWhep,
  mediaClient,
  cellsFor,
  liveEnabled,
}: WallMedia & {
  item: FleetStation;
  meta: StationFleetMeta;
  zh: boolean;
  fps: CameraFps;
  onPreview: (
    item: FleetStation,
    view: CameraView,
    trigger: HTMLElement,
  ) => void;
}) {
  const measuredFps = useRef<HTMLSpanElement>(null);
  const phase = stationPhase(item);
  const cells =
    cellsFor?.(item) ??
    cameraCells(
      publishedCameras(
        item.site?.cameras ?? item.annotations?.["rlark.io/cameras"],
      ),
      zh,
    );
  const alert = fleetAlertLabel(meta, zh);
  return (
    <article className="stations-wall-tile" data-severity={meta.alertSeverity}>
      <CameraWall
        cells={cells}
        node={item.metadata.name}
        namespace={item.metadata.namespace}
        zh={zh}
        online={
          phase === "Bound" ||
          cells.some((cell) => cell.frames || cell.present !== false)
        }
        fps={fps}
        measuredFps={measuredFps}
        onZoom={(view, trigger) => onPreview(item, view, trigger)}
        monitor
        allowWhep={allowWhep}
        mediaClient={mediaClient}
        nodeUID={mediaClient ? item.spec.nodeUID : undefined}
        liveEnabled={liveEnabled}
      />
      <footer>
        <strong title={item.metadata.name}>{item.metadata.name}</strong>
        <span className={`status ${stationStatusClass(phase)}`}>
          <i />
          {stationPhaseLabel(phase, zh)}
        </span>
        {alert && <span className="stations-table-alert">{alert}</span>}
      </footer>
    </article>
  );
}

export function CameraWallView({
  items,
  metaByKey,
  zh,
  fps,
  page,
  onPreview,
  allowWhep,
  mediaClient,
  cellsFor,
  liveEnabled,
}: WallMedia & {
  items: FleetStation[];
  metaByKey: ReadonlyMap<string, StationFleetMeta>;
  zh: boolean;
  fps: CameraFps;
  page: number;
  onPreview: (
    item: FleetStation,
    view: CameraView,
    trigger: HTMLElement,
  ) => void;
}) {
  const [fit, setFit] = useState<WallFit>();
  const wallRef = useRef<HTMLElement>(null);
  const pageCount = Math.max(1, Math.ceil(items.length / WALL_PAGE_SIZE));
  const currentPage = Math.min(page, pageCount);
  // Every cell streams; the page sets the other views' maximum.
  useLayoutEffect(
    () => cameraMediaScheduler.setMaxLiveStreams(WALL_PAGE_SIZE),
    [],
  );
  useLayoutEffect(() => {
    const wall = wallRef.current;
    if (!wall) return;
    let frame = 0;
    const apply = () => {
      const next = measureWall(wall);
      if (!next) return;
      setFit((current) =>
        current &&
        current.videoW === next.videoW &&
        current.gridW === next.gridW &&
        current.fits === next.fits
          ? current
          : next,
      );
    };
    apply();
    const scrollport = pageScrollport(wall);
    const observer = new ResizeObserver(() => {
      window.cancelAnimationFrame(frame);
      frame = window.requestAnimationFrame(apply);
    });
    observer.observe(scrollport);
    observer.observe(wall);
    return () => {
      window.cancelAnimationFrame(frame);
      observer.disconnect();
    };
  }, [items.length, currentPage]);

  return (
    <section
      ref={wallRef}
      className="stations-wall"
      aria-label={zh ? "监控墙" : "Camera wall"}
      data-wall-fits={fit ? String(fit.fits) : undefined}
      data-wall-video-w={fit?.videoW}
      style={
        fit ? { ["--wall-video" as string]: `${fit.videoW}px` } : undefined
      }
    >
      {items.length ? (
        <div
          className="stations-wall-grid"
          data-wall-video-w={fit?.videoW}
          data-wall-grid-w={fit?.gridW}
          style={fit ? { width: fit.gridW } : undefined}
        >
          {items
            .slice(
              (currentPage - 1) * WALL_PAGE_SIZE,
              currentPage * WALL_PAGE_SIZE,
            )
            .map((item) => {
              const key = fleetKey(item);
              return (
                <WallTile
                  key={key}
                  item={item}
                  meta={metaByKey.get(key)!}
                  zh={zh}
                  fps={fps}
                  onPreview={onPreview}
                  allowWhep={allowWhep}
                  mediaClient={mediaClient}
                  cellsFor={cellsFor}
                  liveEnabled={liveEnabled}
                />
              );
            })}
        </div>
      ) : (
        <div className="stations-state muted">
          {zh ? "没有匹配的机器人" : "No matching robots"}
        </div>
      )}
    </section>
  );
}
