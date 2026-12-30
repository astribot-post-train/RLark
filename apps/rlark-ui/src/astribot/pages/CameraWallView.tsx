import { useLayoutEffect, useRef, useState, type Ref } from "react";
import { bilingual } from "../i18n";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import type { CameraMediaClient } from "../lib/cameraRequests";
import type { CameraCell, CameraView } from "../lib/cameras";
import { WALL_PAGE_SIZE, measureWall, type WallFit } from "../lib/cameraWallLayout";
import { clockTone, formatClockOffset, readNodeClock } from "../lib/clockSync";
import { pageOf } from "../lib/paging";
import { robotPlace } from "../lib/robotPlace";
import { stationCameraCells } from "../lib/stationCameras";
import { stationPhase } from "../lib/stationDisplay";
import { fleetAlertLabel, type FleetStation, type StationFleetMeta } from "../lib/stationFleet";
import { keyOf } from "../lib/stationKeys";
import { CameraWall } from "./CameraWall";
// The alert badge on a tile is the table's.
import "./StationsTableView.css";

type WallTileOptions = {
  zh: boolean;
  onPreview: (item: FleetStation, view: CameraView, trigger: HTMLElement) => void;
  // A dialog is open over the wall.
  covered?: boolean;
  // What another page (the guest operator page) changes about the wall: its own way to fetch frames, and which cameras
  // each tile shows.
  mediaClient?: CameraMediaClient;
  cellsFor?: (item: FleetStation) => CameraCell[];
  // The guest page passes false: it has stills and no video.
  liveEnabled?: boolean;
};

function WallTile({
  item,
  meta,
  footerRef,
  zh,
  covered,
  onPreview,
  mediaClient,
  cellsFor,
  liveEnabled,
}: WallTileOptions & {
  item: FleetStation;
  meta: StationFleetMeta;
  footerRef?: Ref<HTMLElement>;
}) {
  const t = bilingual(zh);
  const rate = useRef<HTMLSpanElement>(null);
  const phase = stationPhase(item);
  const cells = cellsFor?.(item) ?? stationCameraCells(item, zh);
  const alert = fleetAlertLabel(meta, zh);
  const place = robotPlace(item.labels);
  const clock = readNodeClock({ labels: item.labels, annotations: item.annotations });
  const clockLevel = clockTone(clock);
  const offline = phase !== "Bound";
  const rightText = offline
    ? t("离线", "Offline")
    : meta.vendorHeld
      ? t("厂商", "Vendor")
      : clock
        ? formatClockOffset(clock.offset_ms, { compact: true, decimals: 2 })
        : t("在线", "Online");
  const rightClass = offline
    ? "is-muted"
    : meta.vendorHeld
      ? "is-muted"
      : clock
        ? `is-clock-${clockLevel}`
        : "is-clock-ok";

  return (
    <article
      className="stations-wall-tile"
      data-severity={meta.alertSeverity}
      data-offline={offline || undefined}
    >
      <div className="stations-wall-media">
        <CameraWall
          cells={cells}
          node={item.metadata.name}
          namespace={item.metadata.namespace}
          zh={zh}
          online={!offline || cells.some((cell) => cell.frames)}
          covered={covered}
          rate={rate}
          onZoom={(view, trigger) => onPreview(item, view, trigger)}
          monitor
          mediaClient={mediaClient}
          nodeUID={mediaClient ? item.spec.nodeUID : undefined}
          liveEnabled={liveEnabled}
        />
        {alert ? (
          <span className={`stations-wall-badge is-sev-${meta.alertSeverity || 1}`} title={alert}>
            {alert}
          </span>
        ) : meta.occupied ? (
          <span className="stations-wall-badge is-claim">{t("Run 占用", "In use")}</span>
        ) : null}
      </div>
      <footer ref={footerRef}>
        <span className="stations-wall-name" title={item.metadata.name}>
          {place && <strong>{place}</strong>}
          <small>{item.metadata.name}</small>
        </span>
        <span className={`stations-wall-metric ${rightClass}`}>{rightText}</span>
      </footer>
    </article>
  );
}

// The tile size that fits the whole page of the wall on screen, measured again when the page or the wall resizes.
function useWallFit(itemCount: number, page: number) {
  const [fit, setFit] = useState<WallFit>();
  const wallRef = useRef<HTMLElement>(null);
  const gridRef = useRef<HTMLDivElement>(null);
  const tileFooterRef = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const wall = wallRef.current!;
    const scrollport = wall.closest<HTMLElement>(".page-content")!;
    let frame = 0;
    const apply = () => {
      const [grid, tileFooter] = [gridRef.current, tileFooterRef.current];
      const filters = scrollport.querySelector(".stations-toolbar, .stations-fleet-filters");
      // The robot operator's page has no console footer: its wall keeps the size of the stylesheet.
      const pageFooter = document.querySelector(".platform-footer");
      if (!grid || !tileFooter || !pageFooter || !filters) return;
      const next = measureWall({ wall, grid, tileFooter, scrollport, filters, pageFooter });
      setFit((current) =>
        current?.videoW === next.videoW && current.gridW === next.gridW ? current : next,
      );
    };
    apply();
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
  }, [itemCount, page]);
  return { fit, wallRef, gridRef, tileFooterRef };
}

export function CameraWallView({
  items,
  metaByKey,
  page,
  ...tile
}: WallTileOptions & {
  items: FleetStation[];
  metaByKey: ReadonlyMap<string, StationFleetMeta>;
  page: number;
}) {
  const t = bilingual(tile.zh);
  const shown = pageOf(items, WALL_PAGE_SIZE, page);
  const { fit, wallRef, gridRef, tileFooterRef } = useWallFit(items.length, shown.page);
  // Every cell plays; the page sets the other views' maximum.
  useLayoutEffect(() => cameraMediaScheduler.setMaxLiveStreams(WALL_PAGE_SIZE), []);

  return (
    <section
      ref={wallRef}
      className="stations-wall"
      aria-label={t("监控墙", "Camera wall")}
      style={fit && { ["--wall-video" as string]: `${fit.videoW}px` }}
    >
      {items.length ? (
        <div ref={gridRef} className="stations-wall-grid" style={fit && { width: fit.gridW }}>
          {shown.items.map((item, index) => {
            const key = keyOf(item);
            const footerRef = index === 0 ? tileFooterRef : undefined;
            return <WallTile key={key} item={item} meta={metaByKey.get(key)!} footerRef={footerRef} {...tile} />;
          })}
        </div>
      ) : (
        <div className="stations-state muted">{t("没有匹配的机器人", "No matching robots")}</div>
      )}
    </section>
  );
}
