import { useRef, type ComponentProps, type KeyboardEvent, type ReactNode } from "react";
import type { StationItem } from "../api";
import type { NodeRef } from "../components/NodeName";
import type { CameraCell, CameraFps, CamerasReport, CameraView } from "../lib/cameras";
import { robotMaintenanceState, robotSelfCheckState } from "../lib/robotPower.js";
import { robotVersions } from "../lib/robotVersions";
import { stationCardNameID } from "../lib/stationElementIDs";
import { tilePlaceholder, type StationTileState } from "../lib/stationTile";
import { CameraWall } from "./CameraWall";
import type { StationPower } from "./StationTileActions";
import { StationTileOverlay, type TileOverlayFacts } from "./StationTileOverlay";

// What the administrator's and the robot operator's page both give a robot's card.
export interface TileCard {
  station: StationItem;
  node: NodeRef;
  labels?: Record<string, string>;
  zh: boolean;
  expanded: boolean;
  chosen: boolean;
  power: StationPower;
  liveEnabled: boolean;
  fps: CameraFps;
  onToggle: () => void;
  onChoose: (checked: boolean) => void;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
  onKeyDown: (event: KeyboardEvent<HTMLElement>) => void;
}

function needsAttention({ power, offline }: StationTileState, labels?: Record<string, string>): boolean {
  const faulted = power === "fault" || power === "estop" || robotSelfCheckState(labels) === "failed";
  return (!offline && faulted) || Boolean(robotMaintenanceState(labels));
}

// A robot's cameras with the identity line over them, and the dock of its states and buttons.
export function StationTile({ card, tile, report, cells, media, overlay, dock, footer }: {
  card: TileCard;
  tile: StationTileState;
  report?: CamerasReport;
  cells: CameraCell[];
  media: Pick<ComponentProps<typeof CameraWall>, "allowWhep" | "mediaClient" | "nodeUID">;
  overlay: TileOverlayFacts;
  dock: ReactNode;
  footer?: ReactNode;
}) {
  const { station, node, labels, zh, expanded, chosen, liveEnabled, fps, onToggle, onChoose, onZoom, onKeyDown } = card;
  const { name, namespace } = station.metadata;
  const placeholder = tilePlaceholder(tile, zh);
  const measuredFps = useRef<HTMLSpanElement>(null);
  // A robot the plane does not see keeps its wall running for each camera that has or may have a picture.
  const showsPictures = tile.online || cells.some((cell) => cell.frames || cell.present !== false);
  const versions = robotVersions(node.metadata.annotations, report, zh);
  const className = [
    "station-tile",
    expanded && "is-expanded",
    chosen && "is-selected",
    tile.phase === "Retired" && "is-retired",
    needsAttention(tile, labels) && "is-alert",
  ].filter(Boolean).join(" ");

  return (
    <article className={className} aria-labelledby={stationCardNameID(station)} onKeyDown={onKeyDown}>
      <CameraWall
        cells={cells} node={name} namespace={namespace} zh={zh} online={showsPictures}
        expanded={expanded} liveEnabled={liveEnabled} fps={fps} measuredFps={measuredFps}
        onZoom={onZoom} versions={versions.cameras} {...media} placeholder={placeholder}
        overlayTop={(cameraMetrics, cameraVersion) => (
          <StationTileOverlay
            {...overlay} station={station} node={node} labels={labels} zh={zh} tile={tile} versions={versions}
            cameraMetrics={cameraMetrics} cameraVersion={cameraVersion} measuredFps={measuredFps}
            chosen={chosen} expanded={expanded} onChoose={onChoose} onToggle={onToggle}
          />
        )}
      />
      <footer className="station-tile-dock">{dock}</footer>
      {footer}
    </article>
  );
}
