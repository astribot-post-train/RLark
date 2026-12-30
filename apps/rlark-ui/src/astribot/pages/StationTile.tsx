import { useRef, type ComponentProps, type ReactNode, type RefObject } from "react";
import type { CameraCell, CamerasReport } from "../lib/cameras";
import { robotMaintenanceState, robotSelfCheckState } from "../lib/robotHealth";
import { robotVersions } from "../lib/robotVersions";
import { stationCardNameID } from "../lib/stationElementIDs";
import { tilePlaceholder, type StationTileState } from "../lib/stationTile";
import { CameraWall } from "./CameraWall";
import type { TileCard } from "./stationTileCard";
import { StationTileOverlay, type TileOverlayFacts } from "./StationTileOverlay";

function needsAttention({ power, offline }: StationTileState, labels?: Record<string, string>): boolean {
  const faulted = power === "fault" || power === "estop" || robotSelfCheckState(labels) === "failed";
  return (!offline && faulted) || Boolean(robotMaintenanceState(labels));
}

// A robot's cameras with either the compact admin corner overlay (clean 4-cam preview) or the shared top overlay
// (used by the guest operator page), followed by the dock of states and buttons.
export function StationTile({ card, tile, report, cells, media, overlay, preview, dock, footer, className: extraClass }: {
  card: TileCard;
  tile: StationTileState;
  report?: CamerasReport;
  cells: CameraCell[];
  // How the robot operator's page fetches the pictures.
  media?: Pick<ComponentProps<typeof CameraWall>, "mediaClient" | "nodeUID">;
  overlay: TileOverlayFacts;
  // Clean admin preview overlay replacing the dark top gradient when provided.
  preview?: (camera: string, measuredFps: RefObject<HTMLSpanElement | null>) => ReactNode;
  dock: ReactNode;
  footer?: ReactNode;
  className?: string;
}) {
  const { station, node, labels, zh, expanded, chosen, liveEnabled, covered, onZoom, onKeyDown } = card;
  const { name, namespace } = station.metadata;
  const measuredFps = useRef<HTMLSpanElement>(null);
  const placeholder = tilePlaceholder(tile, zh);
  // A robot the plane does not see keeps its wall running for each camera that has or may have a picture.
  const showsPictures = tile.online || cells.some((cell) => cell.frames || cell.present !== false);
  const versions = robotVersions(node.metadata.annotations, report, zh);
  const className = [
    "station-tile",
    extraClass,
    expanded && "is-expanded",
    chosen && "is-selected",
    tile.phase === "Retired" && "is-retired",
    tile.held && "is-vendor-held",
    needsAttention(tile, labels) && "is-alert",
  ].filter(Boolean).join(" ");

  return (
    <article className={className} aria-labelledby={stationCardNameID(station)} onKeyDown={onKeyDown}>
      <CameraWall
        cells={cells} node={name} namespace={namespace} zh={zh} online={showsPictures}
        covered={covered} liveEnabled={liveEnabled} rate={measuredFps}
        onZoom={onZoom} versions={versions.cameras} {...media} placeholder={placeholder}
        overlayTop={(camera) =>
          preview ? (
            preview(camera, measuredFps)
          ) : (
            <StationTileOverlay
              card={card} tile={tile} facts={overlay} versions={versions} camera={camera} measuredFps={measuredFps}
            />
          )
        }
      />
      <footer className="station-tile-dock">{dock}</footer>
      {footer}
    </article>
  );
}
