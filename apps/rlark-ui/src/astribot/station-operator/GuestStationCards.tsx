import { DEFAULT_CAMERA_FPS } from "../lib/cameraRequests";
import type { CameraCell, CameraView } from "../lib/cameras";
import { robotPowerAfter, robotPowerDesired } from "../lib/robotPower.js";
import type { FleetStation } from "../lib/stationFleet";
import { StationCard } from "../pages/StationCard";
import { CardGrid, StationGroup } from "../pages/StationsSharedView";
import { guestCameraMedia } from "./client";
import {
  guestHoldReady,
  guestPictureCells,
  guestRestartReady,
  guestSelectable,
  guestStationKey,
  type GuestStation,
  type RobotStation,
} from "./guestStation";
import type { Action } from "./operatorActions";
import type { GuestFleet } from "./useGuestFleet";

// What the page knows of its robots' commands and the presses that give them.
export interface GuestRobotControls {
  detail?: RobotStation;
  onOpenDetail: (station: RobotStation) => void;
  busy: boolean;
  holdKey: string;
  onHoldStart: (station: RobotStation) => void;
  onHoldEnd: () => void;
  onOperate: (action: Action, targets: RobotStation[]) => void;
}

export interface GuestCardControls extends GuestRobotControls {
  selected: string[];
  onToggleSelect: (key: string, checked: boolean) => void;
  onZoom: (zoom: GuestZoom) => void;
}

export interface GuestZoom {
  station: FleetStation;
  view: CameraView;
  cell?: CameraCell;
}

// The hold button reports press and release for pointer, Space and Enter; restart is one press.
function GuestRobotActions({ station, controls }: { station: RobotStation; controls: GuestCardControls }) {
  const { busy, holdKey, onHoldStart, onHoldEnd, onOperate } = controls;
  const key = guestStationKey(station);
  const heldElsewhere = holdKey !== "" && holdKey !== key;
  const holdKeys = (event: { key: string }) => event.key === " " || event.key === "Enter";
  return <>
    <div className="station-tile-action-group is-pose" role="group" aria-label="回位">
      <button type="button" className="station-tile-action station-operator-hold"
        disabled={!guestHoldReady(station) || busy || heldElsewhere}
        aria-pressed={holdKey === key} aria-describedby="hold-instructions"
        onPointerDown={(event) => {
          if (event.button !== 0 || !event.isPrimary) return;
          event.currentTarget.setPointerCapture(event.pointerId);
          onHoldStart(station);
        }}
        onLostPointerCapture={onHoldEnd} onPointerCancel={onHoldEnd}
        onKeyDown={(event) => {
          if (!holdKeys(event) || event.repeat) return;
          event.preventDefault();
          onHoldStart(station);
        }}
        onKeyUp={(event) => { if (holdKeys(event)) onHoldEnd(); }}
        onBlur={onHoldEnd}>按住回位</button>
    </div>
    <div className="station-tile-action-group is-restart" role="group" aria-label="整机">
      <button type="button" className="station-tile-action is-restart" disabled={!guestRestartReady(station) || busy}
        onClick={() => onOperate("restart", [station])}>整机重启</button>
    </div>
  </>;
}

function GuestStationCard({ station, controls }: { station: GuestStation; controls: GuestCardControls }) {
  const { detail, busy, selected, onOperate, onToggleSelect, onZoom } = controls;
  const key = guestStationKey(station);
  return <StationCard variant="robot" zh station={station} node={{ metadata: { name: station.metadata.name } }}
    labels={station.labels} liveEnabled={false} fps={DEFAULT_CAMERA_FPS}
    expanded={detail !== undefined && guestStationKey(detail) === key}
    chosen={selected.includes(key)}
    power={{ pending: busy, press: (action) => onOperate(robotPowerAfter(action, robotPowerDesired(station.labels)), [station]) }}
    onToggle={() => controls.onOpenDetail(station)}
    onChoose={(checked) => onToggleSelect(key, checked)}
    onZoom={(view) => onZoom({ station, view, cell: guestPictureCells(station).find((cell) => cell.view === view) })}
    guest={{
      actions: <GuestRobotActions station={station} controls={controls} />,
      chooseDisabled: !guestSelectable(station),
      mediaClient: guestCameraMedia,
      nodeUID: station.spec.nodeUID,
    }} />;
}

export function GuestStationGroups({ fleet, controls }: { fleet: GuestFleet; controls: GuestCardControls }) {
  return <>
    {fleet.groups.map(({ id, cards, ...counts }) => (
      <StationGroup key={id} name={id} zh {...counts} onToggle={() => fleet.toggleGroup(id)}>
        <CardGrid items={cards} className="is-robot-grid"
          renderCard={(station) => <GuestStationCard station={station} controls={controls} />} />
      </StationGroup>
    ))}
  </>;
}
