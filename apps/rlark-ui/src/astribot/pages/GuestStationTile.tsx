import type { ReactNode } from "react";
import type { CameraMediaClient } from "../lib/cameraRequests";
import { guestSnapshotCells } from "../lib/cameras";
import { stationTileState } from "../lib/stationTile";
import { StationTile } from "./StationTile";
import { StationTileActions } from "./StationTileActions";
import type { TileCard } from "./stationTileCard";
import { PowerPills, TileStatusGroup } from "./StationTileStatus";

export interface StationGuest {
  actions: ReactNode;
  chooseDisabled: boolean;
  mediaClient: CameraMediaClient;
  nodeUID: string;
}

// The robot operator's page: power, driver, hold-to-home and restart, plus JPEG snapshots of a bound robot. Its
// API reports nothing for the administrator's other controls, the facts and the recovery line.
export function GuestStationTile({ card, guest }: { card: TileCard; guest: StationGuest }) {
  const { station, labels, zh } = card;
  const { actions, chooseDisabled, mediaClient, nodeUID } = guest;
  const tile = stationTileState(station, labels);
  return (
    <StationTile
      card={card}
      tile={tile}
      cells={guestSnapshotCells(undefined, zh, tile.online)}
      media={{ allowWhep: false, mediaClient, nodeUID }}
      overlay={{ chooseDisabled }}
      dock={
        <>
          <TileStatusGroup zh={zh}><PowerPills tile={tile} zh={zh} /></TileStatusGroup>
          <StationTileActions card={card} tile={tile}>{actions}</StationTileActions>
        </>
      }
    />
  );
}
