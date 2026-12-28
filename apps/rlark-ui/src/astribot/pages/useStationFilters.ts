import { useState } from "react";
import type { StationFilterValues } from "../lib/stationFleetView";

export function useStationFilters() {
  // One object, replaced only when a value changes: the page's memos and its return to page 1 follow it.
  const [values, setValues] = useState<StationFilterValues>({
    clusterID: "",
    phase: "",
    search: "",
    summaryFilter: "",
    alertOnly: false,
    model: "",
    zone: "",
    powerFilter: "all",
    occupancy: "all",
    sort: "place",
  });
  const setter =
    <Key extends keyof StationFilterValues>(key: Key) =>
    (value: StationFilterValues[Key]) =>
      setValues((current) => (current[key] === value ? current : { ...current, [key]: value }));

  return {
    values,
    ...values,
    setClusterID: setter("clusterID"),
    setPhase: setter("phase"),
    setSearch: setter("search"),
    setSummaryFilter: setter("summaryFilter"),
    setAlertOnly: setter("alertOnly"),
    setModel: setter("model"),
    setZone: setter("zone"),
    setPowerFilter: setter("powerFilter"),
    setOccupancy: setter("occupancy"),
    setSort: setter("sort"),
  };
}
