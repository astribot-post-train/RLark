import { useCallback, useSyncExternalStore } from "react";
import type { StationItem } from "../api";
import type { CRDNode } from "../../types";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { useRobotCommands } from "../components/useRobotCommands";
import { cameraCells, publishedCameras } from "../lib/cameras";
import { vendorPageURL } from "../lib/nodeNetwork";
import { readRejoinObservation, subscribeRejoinObservation } from "../lib/rejoinObservations";
import { desiredPoseView } from "../lib/robotPose";
import type { RobotRejoinObservation } from "../lib/robotRejoinTask";
import { stationRecoveryHint } from "../lib/stationDisplay";
import { stationFacts } from "../lib/stationDrawer";
import { offlineCell } from "../lib/stationFleet";
import { stationTileState, tilePlaceholder, type StationTileState } from "../lib/stationTile";
import { AdminTileActions } from "./AdminTileActions";
import { StationTile } from "./StationTile";
import type { StationAdmin, TileCard, TileCommands } from "./stationTileCard";
import { StationTileRecovery, type StationRejoinControl } from "./StationTileRecovery";
import { StationTileStatus } from "./StationTileStatus";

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
  const { station, node, labels, zh } = card;
  const { restart, powerNote, now } = admin;
  const { name, namespace } = station.metadata;
  const { annotations } = node.metadata;
  const reached = !tilePlaceholder(tile, zh);
  const robot: TileCommands = {
    commands: useRobotCommands(station, labels, annotations, zh),
    poseRobot: { key: `${namespace}/${name}`, node: name, namespace, labels: reached ? labels : {}, powerNote },
    desiredPose: desiredPoseView(labels, annotations?.["rlark.io/power"], zh),
  };
  return (
    <>
      <StationTileStatus card={card} tile={tile} robot={robot} restart={restart} rejoin={observedRejoin} now={now} />
      <AdminTileActions card={card} tile={tile} robot={robot} restart={restart} />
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
