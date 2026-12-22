import { memo, useCallback, useRef, useSyncExternalStore, type KeyboardEvent, type ReactNode } from "react";
import type { StationItem } from "../api";
import type { ClusterSummary } from "../../types";
import type { NodeRef } from "../components/NodeName";
import { useRobotCommands } from "../components/useRobotCommands";
import { bilingual } from "../i18n";
import {
  cameraCells, guestSnapshotCells, publishedCameras,
  type CameraCell, type CameraFps, type CameraMediaClient, type CameraView,
} from "../lib/cameras";
import type { Machine } from "../lib/machine.js";
import { readRejoinObservation, subscribeRejoinObservation } from "../lib/rejoinObservations";
import { desiredPoseView } from "../lib/robotPose";
import { robotMaintenanceState, robotSelfCheckState } from "../lib/robotPower.js";
import { robotVersions } from "../lib/robotVersions";
import type { NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import { stationRecoveryHint } from "../lib/stationDisplay";
import { stationFacts } from "../lib/stationDrawer";
import { stationCardNameID } from "../lib/stationElementIDs";
import { stationTileState, type StationTileState } from "../lib/stationTile";
import { CameraWall } from "./CameraWall";
import { StationControlRow } from "./StationControlRow";
import { StationTileActions, type StationPower, type StationRestart } from "./StationTileActions";
import { StationTileOverlay } from "./StationTileOverlay";
import { StationTileRecovery, type StationRecheck, type StationRejoinControl } from "./StationTileRecovery";
import { StationTileStatus } from "./StationTileStatus";

export type StationCardVariant = "robot" | "control";

interface StationCardProps {
  station: StationItem;
  cluster?: ClusterSummary;
  node: NodeRef;
  siteNode?: SiteNode;
  cameraReport?: string;
  admission?: NodeAdmission;
  labels?: Record<string, string>;
  powerNote?: string;
  siteDataState: "loading" | "ready" | "unavailable";
  now?: number;
  zh: boolean;
  expanded: boolean;
  chosen: boolean;
  power: StationPower;
  restart?: StationRestart;
  recheck?: StationRecheck;
  rejoin?: StationRejoinControl;
  variant: StationCardVariant;
  liveEnabled: boolean;
  fps: CameraFps;
  onToggle: () => void;
  onChoose: (checked: boolean) => void;
  holderMachine?: Machine;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
  // "guest" is the robot operator's page: power, driver, hold-to-home and restart, plus JPEG
  // snapshots of a bound robot. None of the administrator's other controls, nor the facts and recovery
  // line, which take now, recheck and rejoin: the operator API reports nothing for them.
  surface?: "admin" | "guest";
  guestActions?: ReactNode;
  chooseDisabled?: boolean;
  mediaClient?: CameraMediaClient;
  nodeUID?: string;
  mediaActive?: boolean;
}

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

function offlineCell(cell: CameraCell, zh: boolean): CameraCell {
  if (cell.present === false) return cell;
  return {
    ...cell, badge: bilingual(zh)("离线", "Offline"), tone: "stopped", age: "—",
    frames: false, note: undefined, advice: undefined,
  };
}

function placeholderText({ held, offline }: StationTileState, zh: boolean): string | undefined {
  const t = bilingual(zh);
  if (held) return t("归厂商使用", "Held by its vendor");
  return offline ? t("离线", "Offline") : undefined;
}

// A robot: its cameras with the identity line over them, the dock of states and buttons, and the recovery line.
function StationTile({
  station, cluster, node, siteNode, admission, labels, powerNote, siteDataState, now, zh, expanded,
  chosen, power, restart, recheck, rejoin, liveEnabled, fps, onToggle, onChoose, onKeyDown,
  holderMachine, onZoom, cameraReport, surface = "admin", guestActions, chooseDisabled = false,
  mediaClient, nodeUID, mediaActive: guestMediaActive,
}: StationCardProps & { onKeyDown: (event: KeyboardEvent<HTMLElement>) => void }) {
  const admin = surface === "admin";
  const { name, namespace } = station.metadata;
  const annotations = node.metadata.annotations;
  const tile = stationTileState(station, labels);
  const { phase, held, offline, online } = tile;
  const retired = phase === "Retired";
  const placeholder = placeholderText(tile, zh);
  const measuredFps = useRef<HTMLSpanElement>(null);
  const commands = useRobotCommands(station, labels, annotations, zh);
  const observedRejoin = useRejoinObservation(rejoin);

  const published = publishedCameras(cameraReport ?? siteNode?.cameras);
  const versions = robotVersions(annotations, published, zh);
  const fetchPictures = admin || guestMediaActive === true;
  const reportedCells = admin
    ? cameraCells(published, zh, siteDataState !== "unavailable")
    : guestSnapshotCells(published, zh, fetchPictures && phase === "Bound" && !held);
  const cameraList = admin && offline ? reportedCells.map((cell) => offlineCell(cell, zh)) : reportedCells;

  const desiredPose = desiredPoseView(labels, annotations?.["rlark.io/power"], zh);
  const poseRobot = {
    key: `${namespace}/${name}`, node: name, namespace, labels: placeholder ? {} : labels, powerNote,
  };
  const recoveryHint = admin && offline && !retired ? stationRecoveryHint(station, now!, zh) : "";
  const faulted = tile.power === "fault" || tile.power === "estop" || robotSelfCheckState(labels) === "failed";
  const tileAlert = (!offline && faulted) || Boolean(robotMaintenanceState(labels));
  const shared = { tile, poseRobot, annotations, desiredPose, commands, restart, admin, zh };

  return (
    <article
      className={`station-tile${expanded ? " is-expanded" : ""}${chosen ? " is-selected" : ""}${retired ? " is-retired" : ""}${tileAlert ? " is-alert" : ""}`}
      aria-labelledby={stationCardNameID(station)}
      onKeyDown={onKeyDown}
    >
      <CameraWall
        cells={cameraList} node={name} namespace={namespace}
        zh={zh} online={online || cameraList.some((cell) => cell.frames || cell.present !== false)}
        expanded={expanded} liveEnabled={liveEnabled} fps={fps} measuredFps={measuredFps}
        onZoom={onZoom} versions={versions.cameras} allowWhep={admin} mediaClient={mediaClient}
        nodeUID={nodeUID} mediaActive={fetchPictures} placeholder={placeholder}
        overlayTop={(cameraMetrics, cameraVersion) => (
          <StationTileOverlay
            station={station} node={node} siteNode={siteNode} labels={labels} admin={admin} zh={zh}
            tile={tile} admission={admission} versions={versions} holderMachine={holderMachine}
            cameraMetrics={cameraMetrics} cameraVersion={cameraVersion} measuredFps={measuredFps}
            chosen={chosen} chooseDisabled={chooseDisabled} expanded={expanded}
            onChoose={onChoose} onToggle={onToggle}
          />
        )}
      />
      <footer className="station-tile-dock">
        <StationTileStatus {...shared} rejoin={observedRejoin} powerRequest={power.request} now={now} />
        <StationTileActions
          {...shared} placeholder={placeholder} uid={station.spec.nodeUID} labels={labels}
          power={power} guestActions={guestActions}
        />
      </footer>
      {admin && (
        <dl className="station-tile-facts">
          {stationFacts(station, cluster, now!, zh).slice(0, 3).map((fact) => (
            <div key={fact.key}><dt>{fact.label}</dt><dd>{fact.value}</dd></div>
          ))}
        </dl>
      )}
      {admin && (recoveryHint || rejoin!.notice || observedRejoin) && (
        <StationTileRecovery hint={recoveryHint} recheck={recheck!} rejoin={rejoin!} observed={observedRejoin} zh={zh} />
      )}
    </article>
  );
}
