import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { Camera } from "lucide-react";
import { CameraStill } from "../components/CameraStill";
import { CameraVideo } from "../components/CameraVideo";
import { useCameraStill, type CameraStillSource } from "../components/useCameraStill";
import { useWatched } from "../components/useWatched";
import { bilingual } from "../i18n";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import type { CameraMediaClient } from "../lib/cameraRequests";
import type { CameraCell, CameraView } from "../lib/cameras";
import { CameraStrip } from "./CameraStrip";

function snapshotReason(liveEnabled: boolean, zh: boolean) {
  const t = bilingual(zh);
  return liveEnabled
    ? t(
        "同时播放的机器人已到页面设置的上限，每分钟一张静态图；点画面右下角可让它播放",
        "As many robots play as the page allows: a still a minute; click the picture's lower right corner to play it",
      )
    : t(
        "页面选了静态图，每分钟一张",
        "The page is set to stills: one a minute",
      );
}

// Plays this card first: other cards give their live slots up, and it outranks them from now on.
function pinCard(leaseID: string) {
  for (const activeID of cameraMediaScheduler.activeIds()) {
    if (activeID !== leaseID && activeID.startsWith("card:")) {
      cameraMediaScheduler.promote(activeID, "card");
    }
  }
  cameraMediaScheduler.promote(leaseID, "pinned");
}

// Whether this robot is one of those the page plays live now.
function useLiveSlot(leaseID: string, wanted: boolean) {
  const [granted, setGranted] = useState(false);
  useEffect(() => {
    if (!wanted) return;
    return cameraMediaScheduler.acquire(leaseID, "card", setGranted);
  }, [leaseID, wanted]);
  return wanted && granted;
}

// The main camera as a still, or what stands in its place while there is none.
function MainStill({ cell, source, wanted, zh }: {
  cell: CameraCell;
  source: Omit<CameraStillSource, "view">;
  wanted: boolean;
  zh: boolean;
}) {
  const still = useCameraStill({ ...source, view: cell.view }, wanted);
  return (
    <CameraStill still={still} zh={zh}>
      {cell.tone === "failed" ? (
        <span className="station-tile-placeholder">
          {cell.name} · {cell.badge}
        </span>
      ) : (
        <Camera size={22} aria-hidden="true" />
      )}
    </CameraStill>
  );
}

function MainCamera({ big, source, showing, streaming, placeholder, rate, zh, onZoom }: {
  big: CameraCell;
  source: Omit<CameraStillSource, "view">;
  showing: boolean;
  streaming: boolean;
  placeholder?: string;
  rate: RefObject<HTMLSpanElement | null>;
  zh: boolean;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
}) {
  const present = big.present !== false;
  const picture = () => {
    if (!present) return <span aria-hidden="true">—</span>;
    if (placeholder) return <span className="station-tile-placeholder">{placeholder}</span>;
    if (!streaming || !big.frames) return <MainStill cell={big} source={source} wanted={showing && big.frames} zh={zh} />;
    return (
      <CameraVideo
        node={source.node} namespace={source.namespace} view={big.view} quality="small" rate={rate} zh={zh}
        trouble={big.tone === "failed" ? big.badge : ""}
      />
    );
  };
  return (
    <button
      type="button"
      className={`station-camera is-big${present ? "" : " is-missing"}`}
      onClick={(event) => onZoom(big.view, event.currentTarget)}
      aria-haspopup="dialog"
      aria-label={`${big.name} · ${big.badge}`}
      title={[big.badge, big.note, big.advice].filter(Boolean).join(" · ")}
    >
      <span className={`station-camera-frame is-${big.tone}`}>{picture()}</span>
    </button>
  );
}

// A robot's cameras as the tile's media surface: the main view's video, and under it the other views' (a monitor tile
// has the main view alone). A click on a picture enlarges that camera and never expands the card. Nothing is asked for
// while the tile is off screen, in a hidden tab, offline or under a dialog.
export function CameraWall({
  cells,
  versions = {},
  node,
  namespace,
  zh,
  online,
  covered = false,
  liveEnabled = true,
  monitor = false,
  placeholder,
  rate,
  onZoom,
  overlayTop,
  mediaClient,
  nodeUID,
}: {
  cells: CameraCell[];
  // Each camera's version (firmware or USB device release).
  versions?: Partial<Record<CameraView, string>>;
  node: string;
  namespace: string;
  zh: boolean;
  online: boolean;
  covered?: boolean;
  liveEnabled?: boolean;
  monitor?: boolean;
  // What stands in the picture's place while there is none to show: why.
  placeholder?: string;
  // Where the main view's measured frame rate is written, or that it is stills.
  rate: RefObject<HTMLSpanElement | null>;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
  // Drawn over the main view, given that camera's name and version.
  overlayTop?: (camera: string) => ReactNode;
  // Guest operator page client; nodeUID pins those requests to the listed node.
  mediaClient?: CameraMediaClient;
  nodeUID?: string;
}) {
  const t = bilingual(zh);
  const wall = useRef<HTMLDivElement>(null);
  const [big, ...small] = cells;
  const showing = useWatched(wall) && online && !covered && !placeholder && cells.some((cell) => cell.frames);
  const leaseID = `${monitor ? "wall" : "card"}:${namespace}/${node}`;
  const streaming = useLiveSlot(leaseID, showing && liveEnabled);
  const stills = showing && !streaming;

  useEffect(() => {
    const label = rate.current;
    if (!label || !stills) return;
    label.textContent = zh ? "静态图" : "Stills";
    label.title = mediaClient ? "" : snapshotReason(liveEnabled, zh);
    return () => {
      label.textContent = "";
      label.title = "";
    };
  }, [rate, stills, liveEnabled, mediaClient, zh]);

  const pictures = { source: { node, namespace, mediaClient, nodeUID }, showing, streaming, zh, onZoom };
  return (
    <div ref={wall} className="station-tile-media" role="group" aria-label={t("相机", "Cameras")}>
      <div className="station-tile-main">
        {big ? (
          <MainCamera big={big} placeholder={placeholder} rate={rate} {...pictures} />
        ) : (
          <div className="station-camera is-big is-empty" aria-hidden="true">
            <span className="station-camera-frame">
              <Camera size={22} aria-hidden="true" />
            </span>
          </div>
        )}
        {overlayTop?.(big ? [big.name, versions[big.view]].filter(Boolean).join(" · ") : "")}
        {stills && liveEnabled && (
          <button type="button" className="station-camera-pin" onClick={() => pinCard(leaseID)}>
            {t("静态图 · 点击播放", "Still · Click to play")}
          </button>
        )}
      </div>
      {!monitor && small.length > 0 && (
        <CameraStrip cells={small} versions={versions} covered={Boolean(placeholder)} {...pictures} />
      )}
    </div>
  );
}
