import { memo, useCallback, useRef, useSyncExternalStore, type KeyboardEvent, type ReactNode } from "react";
import type { StationItem } from "../api";
import type { ClusterSummary } from "../../types";
import type { NodeRef } from "../components/NodeName";
import { useRobotCommands } from "../components/useRobotCommands";
import { bilingual } from "../i18n";
import {
  cameraCells, guestSnapshotCells, publishedCameras,
  type CameraFps, type CameraMediaClient, type CameraView,
} from "../lib/cameras";
import type { Machine } from "../lib/machine.js";
import { readRejoinObservation, subscribeRejoinObservation } from "../lib/rejoinObservations";
import type { StationRestart } from "../lib/nodeRestart";
import { desiredPoseView } from "../lib/robotPose";
import { robotMaintenanceState, robotSelfCheckState } from "../lib/robotPower.js";
import type { RobotRejoinObservation } from "../lib/robotRejoinTask";
import { robotVersions } from "../lib/robotVersions";
import type { NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import { stationRecoveryHint } from "../lib/stationDisplay";
import { stationFacts } from "../lib/stationDrawer";
import { offlineCell } from "../lib/stationFleet";
import { stationCardNameID } from "../lib/stationElementIDs";
import { stationTileState, type StationTileState } from "../lib/stationTile";
import { CameraWall } from "./CameraWall";
import { StationControlRow } from "./StationControlRow";
import { StationTileActions, type StationPower } from "./StationTileActions";
import { StationTileOverlay } from "./StationTileOverlay";
import { StationTileRecovery, type StationRecheck, type StationRejoinControl } from "./StationTileRecovery";
import { StationTileStatus } from "./StationTileStatus";

export type StationCardVariant = "robot" | "control";

// What only the administrator's page knows of a robot, and does to it.
interface StationAdmin {
  now: number;
  siteDataState: "loading" | "ready" | "unavailable";
  cluster?: ClusterSummary;
  siteNode?: SiteNode;
  cameraReport?: string;
  admission?: NodeAdmission;
  holderMachine?: Machine;
  powerNote?: string;
  restart?: StationRestart;
  recheck: StationRecheck;
  rejoin: StationRejoinControl;
}

// The robot operator's page: power, driver, hold-to-home and restart, plus JPEG snapshots of a bound robot. Its
// API reports nothing for the administrator's other controls, the facts and the recovery line.
interface StationGuest {
  actions: ReactNode;
  chooseDisabled: boolean;
  mediaClient: CameraMediaClient;
  nodeUID: string;
}

type StationCardProps = {
  station: StationItem;
  node: NodeRef;
  labels?: Record<string, string>;
  zh: boolean;
  expanded: boolean;
  chosen: boolean;
  power: StationPower;
  variant: StationCardVariant;
  liveEnabled: boolean;
  fps: CameraFps;
  onToggle: () => void;
  onChoose: (checked: boolean) => void;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
} & ({ admin: StationAdmin; guest?: undefined } | { guest: StationGuest; admin?: undefined });

export const StationCard = memo(function StationCard(props: StationCardProps) {
  const { station, node, zh, expanded, onToggle, variant } = props;
  const onKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    if (event.key !== "Escape" || !expanded) return;
    event.preventDefault();
    onToggle();
  };
  if (variant === "control") {
    return (
      <StationControlRow station={station} node={node} zh={zh} expanded={expanded} onToggle={onToggle} onKeyDown={onKeyDown} />
    );
  }
  return <StationTile {...props} onKeyDown={onKeyDown} />;
});

// What a rejoin under way last published for the card; until then, what the page read.
function useRejoinObservation(rejoin?: StationRejoinControl) {
  const liveKey = rejoin?.liveKey ?? "";
  const subscribe = useCallback(
    (listener: () => void) => subscribeRejoinObservation(liveKey, listener),
    [liveKey],
  );
  const read = useCallback(() => readRejoinObservation(liveKey), [liveKey]);
  return useSyncExternalStore(subscribe, read, () => undefined) ?? rejoin?.task;
}

function placeholderText({ held, offline }: StationTileState, zh: boolean): string | undefined {
  const t = bilingual(zh);
  if (held) return t("归厂商使用", "Held by its vendor");
  return offline ? t("离线", "Offline") : undefined;
}

// The robot's published camera report and its wall's cells; the operator's page has no report and asks for snapshots.
function tileCameras(admin: StationAdmin | undefined, { online, offline }: StationTileState, zh: boolean) {
  const published = publishedCameras(admin?.cameraReport ?? admin?.siteNode?.cameras);
  if (!admin) return { published, cells: guestSnapshotCells(published, zh, online) };
  const cells = cameraCells(published, zh, admin.siteDataState !== "unavailable");
  return { published, cells: offline ? cells.map((cell) => offlineCell(cell, zh)) : cells };
}

function needsAttention({ power, offline }: StationTileState, labels?: Record<string, string>): boolean {
  const faulted = power === "fault" || power === "estop" || robotSelfCheckState(labels) === "failed";
  return (!offline && faulted) || Boolean(robotMaintenanceState(labels));
}

// The facts line and, while the robot is offline or a rejoin has something to say, the recovery line.
function AdminFooter({ station, admin, tile, observedRejoin, zh }: {
  station: StationItem;
  admin: StationAdmin;
  tile: StationTileState;
  observedRejoin?: RobotRejoinObservation;
  zh: boolean;
}) {
  const { cluster, now, recheck, rejoin } = admin;
  const recoverable = tile.offline && tile.phase !== "Retired";
  const hint = recoverable ? stationRecoveryHint(station, now, zh) : "";
  return (
    <>
      <dl className="station-tile-facts">
        {stationFacts(station, cluster, now, zh).slice(0, 3).map((fact) => (
          <div key={fact.key}><dt>{fact.label}</dt><dd>{fact.value}</dd></div>
        ))}
      </dl>
      {(hint || rejoin.notice || observedRejoin) && (
        <StationTileRecovery hint={hint} recheck={recheck} rejoin={rejoin} observed={observedRejoin} zh={zh} />
      )}
    </>
  );
}

// A robot: its cameras with the identity line over them, the dock of states and buttons, and the recovery line.
function StationTile({
  station, node, labels, admin, guest, zh, expanded, chosen, power, liveEnabled, fps, onToggle, onChoose, onZoom, onKeyDown,
}: StationCardProps & { onKeyDown: (event: KeyboardEvent<HTMLElement>) => void }) {
  const { name, namespace } = station.metadata;
  const annotations = node.metadata.annotations;
  const tile = stationTileState(station, labels);
  const placeholder = placeholderText(tile, zh);
  const measuredFps = useRef<HTMLSpanElement>(null);
  const commands = useRobotCommands(station, labels, annotations, zh);
  const observedRejoin = useRejoinObservation(admin?.rejoin);
  const { published, cells } = tileCameras(admin, tile, zh);
  // A robot the plane does not see keeps its wall running for each camera that has or may have a picture.
  const showsPictures = tile.online || cells.some((cell) => cell.frames || cell.present !== false);
  const versions = robotVersions(annotations, published, zh);
  const shared = {
    tile, annotations, commands, zh, admin: Boolean(admin), restart: admin?.restart,
    poseRobot: {
      key: `${namespace}/${name}`, node: name, namespace,
      labels: placeholder ? {} : labels, powerNote: admin?.powerNote,
    },
    desiredPose: desiredPoseView(labels, annotations?.["rlark.io/power"], zh),
  };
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
        onZoom={onZoom} versions={versions.cameras} allowWhep={Boolean(admin)} mediaClient={guest?.mediaClient}
        nodeUID={guest?.nodeUID} placeholder={placeholder}
        overlayTop={(cameraMetrics, cameraVersion) => (
          <StationTileOverlay
            station={station} node={node} siteNode={admin?.siteNode} labels={labels} admin={Boolean(admin)} zh={zh}
            tile={tile} admission={admin?.admission} versions={versions} holderMachine={admin?.holderMachine}
            cameraMetrics={cameraMetrics} cameraVersion={cameraVersion} measuredFps={measuredFps}
            chosen={chosen} chooseDisabled={guest?.chooseDisabled ?? false} expanded={expanded}
            onChoose={onChoose} onToggle={onToggle}
          />
        )}
      />
      <footer className="station-tile-dock">
        <StationTileStatus {...shared} rejoin={observedRejoin} powerRequest={power.request} now={admin?.now} />
        <StationTileActions
          {...shared} placeholder={placeholder} uid={station.spec.nodeUID} labels={labels}
          power={power} guestActions={guest?.actions}
        />
      </footer>
      {admin && <AdminFooter station={station} admin={admin} tile={tile} observedRejoin={observedRejoin} zh={zh} />}
    </article>
  );
}
