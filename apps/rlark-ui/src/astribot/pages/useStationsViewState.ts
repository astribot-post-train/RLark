import { useCallback, useEffect, useLayoutEffect, useState } from "react";
import { usePersistentState } from "../../hooks";
import type { StationItem } from "../api";
import { DEFAULT_CAMERA_FPS, type CameraFps } from "../lib/cameraRequests";
import {
  LIVE_STREAM_CHOICES,
  liveStreamLimit,
  type LiveStreamChoice,
} from "../lib/cameraLiveSettings";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import { defaultViewModeForCount, type FleetViewMode } from "../lib/stationFleetFilters";
import type { StationFilterValues } from "../lib/stationFleetView";
import { selectionKey } from "../lib/stationKeys";
import { useStationFilters } from "./useStationFilters";
import { useStationOverlays } from "./useStationOverlays";

// Browsers keep the view as its bare name, which usePersistentState, reading JSON, would drop.
const VIEW_STORAGE_KEY = "rlark.stations.view";

function savedViewMode(): FleetViewMode | null {
  try {
    const mode = localStorage.getItem(VIEW_STORAGE_KEY);
    return mode === "table" || mode === "cards" || mode === "wall" ? mode : null;
  } catch {
    return null;
  }
}

function useSavedView() {
  const [savedView, setSavedView] = useState<FleetViewMode | null>(savedViewMode);
  const changeView = useCallback((mode: FleetViewMode) => {
    setSavedView(mode);
    try {
      localStorage.setItem(VIEW_STORAGE_KEY, mode);
    } catch {
      /* The current view is still available. */
    }
  }, []);
  return { savedView, changeView };
}

function useCameraSettings() {
  const [cardLive, setCardLive] = useState(true);
  const [storedLiveStreams, setLiveStreams] = usePersistentState<LiveStreamChoice>(
    "rlark.stations.liveStreams",
    "all",
  );
  const known = (LIVE_STREAM_CHOICES as readonly LiveStreamChoice[]).includes(storedLiveStreams);
  const liveStreams = known ? storedLiveStreams : "all";
  const [fps, setFps] = usePersistentState<CameraFps>(
    "rlark.stations.cameraFps",
    DEFAULT_CAMERA_FPS,
  );
  return { cardLive, setCardLive, liveStreams, setLiveStreams, fps, setFps };
}

function useFleetLayout(filterValues: StationFilterValues) {
  const savedView = useSavedView();
  const cameraSettings = useCameraSettings();
  const [initialView, setInitialView] = useState<FleetViewMode>();
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const [cardPage, setCardPage] = useState(1);
  const [cardPageSize, setCardPageSize] = useState(48);
  const [wallKeys, setWallKeys] = useState<Set<string>>(new Set());
  const [wallPage, setWallPage] = useState(1);

  useEffect(() => {
    setCardPage(1);
    setWallPage(1);
  }, [filterValues]);

  const toggleGroup = useCallback((id: string) => {
    setCollapsed((current) => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
    setCardPage(1);
  }, []);

  return {
    ...savedView,
    ...cameraSettings,
    initialView,
    setInitialView,
    collapsed,
    toggleGroup,
    cardPage,
    setCardPage,
    cardPageSize,
    setCardPageSize,
    wallKeys,
    setWallKeys,
    wallPage,
    setWallPage,
  };
}

function useStationSelection() {
  const [chosen, setChosen] = useState<Set<string>>(new Set());
  const choose = useCallback((item: StationItem, checked: boolean) => {
    setChosen((current) => {
      const next = new Set(current);
      if (checked) next.add(selectionKey(item));
      else next.delete(selectionKey(item));
      return next;
    });
  }, []);
  return { chosen, setChosen, choose };
}

export type StationSelection = ReturnType<typeof useStationSelection>;

export function useStationsViewState() {
  const filters = useStationFilters();
  return {
    filters,
    viewState: useFleetLayout(filters.values),
    selection: useStationSelection(),
    overlays: useStationOverlays(),
  };
}

// The view shown: the one chosen, or what suits the number of robots once the first read is in. The cards' live
// streams get the slots their robots can use.
export function useStationsViewSync(
  { savedView, initialView, setInitialView, liveStreams }: ReturnType<typeof useFleetLayout>,
  { read, robotCount, cardRobots }: { read: boolean; robotCount: number; cardRobots: number },
): FleetViewMode {
  const view = defaultViewModeForCount(robotCount, savedView ?? initialView ?? null);

  useEffect(() => {
    if (read && !initialView) setInitialView(defaultViewModeForCount(robotCount, null));
  }, [read, initialView, robotCount, setInitialView]);

  const liveLimit = liveStreamLimit(liveStreams, cardRobots);
  useLayoutEffect(() => {
    if (view !== "wall") cameraMediaScheduler.setMaxLiveStreams(liveLimit);
  }, [view, liveLimit]);

  return view;
}
