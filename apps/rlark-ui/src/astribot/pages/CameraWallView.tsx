import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { bilingual } from "../i18n";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import type { CameraCell, CameraFps, CameraMediaClient, CameraView } from "../lib/cameras";
import { WALL_PAGE_SIZE, measureWall, pageScrollport, type WallFit } from "../lib/cameraWallLayout";
import { stationPhase, stationPhaseLabel, stationStatusClass } from "../lib/stationDisplay";
import { stationCameraCells } from "../lib/stationCameras";
import { fleetAlertLabel, type FleetStation, type StationFleetMeta } from "../lib/stationFleet";
import { CameraWall } from "./CameraWall";
import { keyOf } from "../lib/stationKeys";
// The alert badge on a tile is the table's.
import "./StationsTableView.css";

type WallTileOptions = {
  zh: boolean;
  fps: CameraFps;
  onPreview: (item: FleetStation, view: CameraView, trigger: HTMLElement) => void;
  // What another page (the guest operator page) changes about the wall: no WHEP, its own way to fetch frames, and
  // which cameras each tile shows.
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
}: WallTileOptions & { item: FleetStation; meta: StationFleetMeta }) {
  const measuredFps = useRef<HTMLSpanElement>(null);
  const phase = stationPhase(item);
  const cells = cellsFor?.(item) ?? stationCameraCells(item, zh);
  const alert = fleetAlertLabel(meta, zh);
  return (
    <article className="stations-wall-tile" data-severity={meta.alertSeverity}>
      <CameraWall
        cells={cells}
        node={item.metadata.name}
        namespace={item.metadata.namespace}
        zh={zh}
        online={phase === "Bound" || cells.some((cell) => cell.frames)}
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

// The tile size that fits the whole page of the wall on screen, measured again when the page or the wall resizes.
function useWallFit(wallRef: RefObject<HTMLElement | null>, itemCount: number, page: number) {
  const [fit, setFit] = useState<WallFit>();
  useLayoutEffect(() => {
    const wall = wallRef.current!;
    let frame = 0;
    const apply = () => {
      const next = measureWall(wall);
      if (!next) return;
      setFit((current) =>
        current?.videoW === next.videoW && current.gridW === next.gridW ? current : next,
      );
    };
    apply();
    const observer = new ResizeObserver(() => {
      window.cancelAnimationFrame(frame);
      frame = window.requestAnimationFrame(apply);
    });
    observer.observe(pageScrollport(wall));
    observer.observe(wall);
    return () => {
      window.cancelAnimationFrame(frame);
      observer.disconnect();
    };
  }, [wallRef, itemCount, page]);
  return fit;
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
  const wallRef = useRef<HTMLElement>(null);
  const pageCount = Math.max(1, Math.ceil(items.length / WALL_PAGE_SIZE));
  const currentPage = Math.min(page, pageCount);
  const fit = useWallFit(wallRef, items.length, currentPage);
  // Every cell streams; the page sets the other views' maximum.
  useLayoutEffect(() => cameraMediaScheduler.setMaxLiveStreams(WALL_PAGE_SIZE), []);

  return (
    <section
      ref={wallRef}
      className="stations-wall"
      aria-label={t("监控墙", "Camera wall")}
      style={fit && { ["--wall-video" as string]: `${fit.videoW}px` }}
    >
      {items.length ? (
        <div className="stations-wall-grid" style={fit && { width: fit.gridW }}>
          {items.slice((currentPage - 1) * WALL_PAGE_SIZE, currentPage * WALL_PAGE_SIZE).map((item) => {
            const key = keyOf(item);
            return <WallTile key={key} item={item} meta={metaByKey.get(key)!} {...tile} />;
          })}
        </div>
      ) : (
        <div className="stations-state muted">{t("没有匹配的机器人", "No matching robots")}</div>
      )}
    </section>
  );
}
