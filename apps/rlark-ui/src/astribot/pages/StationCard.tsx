import { memo, type KeyboardEvent } from "react";
import { AdminStationTile, type StationAdmin } from "./AdminStationTile";
import { GuestStationTile, type StationGuest } from "./GuestStationTile";
import { StationControlRow } from "./StationControlRow";
import type { TileCard } from "./StationTile";

export type StationCardVariant = "robot" | "control";

type StationCardProps = Omit<TileCard, "onKeyDown"> & { variant: StationCardVariant } & (
  { admin: StationAdmin; guest?: undefined } | { guest: StationGuest; admin?: undefined }
);

export const StationCard = memo(function StationCard({ variant, admin, guest, ...shown }: StationCardProps) {
  const { station, node, zh, expanded, onToggle } = shown;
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
  const card = { ...shown, onKeyDown };
  return admin ? <AdminStationTile card={card} admin={admin} /> : <GuestStationTile card={card} guest={guest} />;
});
