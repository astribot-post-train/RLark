import type { ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import type { StationItem } from "../api";
import { stationDetailsID, stationExpanderID } from "../lib/stationElementIDs";

// Opens and closes a station's details. label names it where children, what it says beside its chevron, do not.
export function StationExpander({ station, expanded, className, label, iconSize, onToggle, children }: {
  station: StationItem;
  expanded: boolean;
  className: string;
  label?: string;
  iconSize: number;
  onToggle: () => void;
  children?: ReactNode;
}) {
  const detailsID = stationDetailsID(station);
  const expanderID = stationExpanderID(station);
  return (
    <button
      id={expanderID} type="button" className={className}
      aria-expanded={expanded} aria-haspopup="dialog" aria-controls={detailsID}
      aria-label={label} title={label} onClick={onToggle}
    >
      {children}
      <ChevronDown size={iconSize} className={expanded ? "is-open" : ""} aria-hidden="true" />
    </button>
  );
}
