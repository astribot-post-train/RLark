import { useCallback, useSyncExternalStore } from "react";
import type { StationItem } from "../api";
import type { ClusterSummary, CRDNode } from "../../types";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { useRobotCommands } from "../components/useRobotCommands";
import { cameraCells, publishedCameras } from "../lib/cameras";
import type { Machine } from "../lib/machine.js";
import { vendorPageURL } from "../lib/nodeNetwork";
import type { StationRestart } from "../lib/nodeRestart";
import { readRejoinObservation, subscribeRejoinObservation } from "../lib/rejoinObservations";
import { desiredPoseView } from "../lib/robotPose";
import type { RobotRejoinObservation } from "../lib/robotRejoinTask";
import type { NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import { stationRecoveryHint } from "../lib/stationDisplay";
import { stationFacts } from "../lib/stationDrawer";
import { offlineCell } from "../lib/stationFleet";
import { stationTileState, tilePlaceholder, type StationTileState } from "../lib/stationTile";
import { AdminTileActions } from "./AdminTileActions";
import { StationTile, type TileCard } from "./StationTile";
import { StationTileRecovery, type StationRecheck, type StationRejoinControl } from "./StationTileRecovery";
import { StationTileStatus } from "./StationTileStatus";

// What only the administrator's page knows of a robot, and does to it.
export interface StationAdmin {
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

// What a rejoin under way last published for the card; until then, what the page read.
function useRejoinObservation({ liveKey, task }: StationRejoinControl) {
  const subscribe = useCallback(
    (listener: () => void) => subscribeRejoinObservation(liveKey, listener),
    [liveKey],
  );
  const read = useCallback(() => readRejoinObservation(liveKey), [liveKey]);
  return useSyncExternalStore(subscribe, read, () => undefined) ?? task;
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

// The dock's two rows. What the plane does not reach is asked nothing: its pose controls get no labels.
function AdminDock({ card, admin, tile, observedRejoin }: {
  card: TileCard;
  admin: StationAdmin;
  tile: StationTileState;
  observedRejoin?: RobotRejoinObservation;
}) {
  const { station, node, labels, power, zh } = card;
  const { name, namespace } = station.metadata;
  const { annotations } = node.metadata;
  const placeholder = tilePlaceholder(tile, zh);
  const shared = {
    tile, annotations, zh, restart: admin.restart,
    commands: useRobotCommands(station, labels, annotations, zh),
    poseRobot: {
      key: `${namespace}/${name}`, node: name, namespace,
      labels: placeholder ? {} : labels, powerNote: admin.powerNote,
    },
    desiredPose: desiredPoseView(labels, annotations?.["rlark.io/power"], zh),
  };
  return (
    <>
      <StationTileStatus {...shared} rejoin={observedRejoin} powerRequest={power.request} now={admin.now} />
      <AdminTileActions {...shared} placeholder={placeholder} uid={station.spec.nodeUID} labels={labels} power={power} />
    </>
  );
}

export function AdminStationTile({ card, admin }: { card: TileCard; admin: StationAdmin }) {
  const { station, node, labels, zh } = card;
  const tile = stationTileState(station, labels);
  const observedRejoin = useRejoinObservation(admin.rejoin);
  const report = publishedCameras(admin.cameraReport);
  const cells = cameraCells(report, zh, admin.siteDataState !== "unavailable");
  const { namespace } = station.metadata;
  const robotNode = { ...node, metadata: { ...node.metadata, namespace, labels } } as CRDNode;
  return (
    <StationTile
      card={card}
      tile={tile}
      report={report}
      cells={tile.offline ? cells.map((cell) => offlineCell(cell, zh)) : cells}
      media={{ allowWhep: true }}
      overlay={{
        siteNode: admin.siteNode,
        admission: admin.admission,
        vendorPage: vendorPageURL(robotNode),
        holderSwitch: <RobotHolderSwitch node={robotNode} machine={admin.holderMachine} zh={zh} />,
      }}
      dock={<AdminDock card={card} admin={admin} tile={tile} observedRejoin={observedRejoin} />}
      footer={<AdminFooter station={station} admin={admin} tile={tile} observedRejoin={observedRejoin} zh={zh} />}
    />
  );
}
