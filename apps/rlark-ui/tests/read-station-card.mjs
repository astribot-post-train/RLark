import { readFile } from "node:fs/promises";

// The source of a station's card: the card, its parts and the commands it sends.
export async function readStationCard() {
  const files = [
    "pages/StationCard.tsx",
    "pages/AdminStationTile.tsx",
    "pages/GuestStationTile.tsx",
    "pages/StationTile.tsx",
    "pages/StationControlRow.tsx",
    "pages/StationTileOverlay.tsx",
    "pages/StationExpander.tsx",
    "pages/StationTileStatus.tsx",
    "pages/StationTileActions.tsx",
    "pages/AdminTileActions.tsx",
    "pages/RobotPowerButton.tsx",
    "pages/StationTileRecovery.tsx",
    "components/useRobotCommands.ts",
    "lib/stationTile.ts",
  ];
  const sources = files.map((file) => readFile(new URL(`../src/astribot/${file}`, import.meta.url), "utf8"));
  return (await Promise.all(sources)).join("\n");
}
