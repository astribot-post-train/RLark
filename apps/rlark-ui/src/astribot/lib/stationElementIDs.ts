import type { StationItem } from "../api.js";

// The DOM ids a station's opener and its details know each other by (aria-controls, returned focus).
export function stationDetailsID({ metadata }: StationItem): string {
  return `station-details-${metadata.namespace}-${metadata.name}`;
}

export function stationCardNameID(station: StationItem): string {
  return `${stationDetailsID(station)}-card-name`;
}

export function stationExpanderID({ metadata }: StationItem): string {
  return `station-expand-${metadata.namespace}-${metadata.name}`;
}
