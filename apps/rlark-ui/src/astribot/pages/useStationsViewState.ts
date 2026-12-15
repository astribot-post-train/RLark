import { useCallback, useEffect, useLayoutEffect, useState } from "react";
import { usePersistentState } from "../../hooks";
import type { StationItem } from "../api";
import { useConfirmHost } from "../components/ConfirmDialog";
import {
  DEFAULT_CAMERA_FPS,
  cameraCells,
  publishedCameras,
  type CameraCell,
  type CameraFps,
  type CameraView,
} from "../lib/cameras";
import {
  LIVE_STREAM_CHOICES,
  liveStreamLimit,
  type LiveStreamChoice,
} from "../lib/cameraLiveSettings";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import type { SiteNode } from "../lib/siteNodeDisplay";
import {
  defaultViewModeForCount,
  type FleetOccupancyFilter,
  type FleetPowerFilter,
  type FleetSortKey,
  type FleetStation,
  type FleetViewMode,
} from "../lib/stationFleet";
import type { SummaryFilter } from "./StationsSharedView";
import { keyOf, selectionKey } from "./useStationsData";

const VIEW_STORAGE_KEY = "rlark.stations.view";

function savedViewMode(): FleetViewMode | null {
  try {
    const mode = localStorage.getItem(VIEW_STORAGE_KEY);
    return mode === "table" || mode === "cards" || mode === "wall" ? mode : null;
  } catch {
    return null;
  }
}

export interface StationZoomState {
  item: StationItem;
  view: CameraView;
  cell?: CameraCell;
  trigger: HTMLElement;
}

export function useStationsViewState() {
  const [clusterID, setClusterID] = useState("");
  const [phase, setPhase] = useState("");
  const [search, setSearch] = useState("");
  const [summaryFilter, setSummaryFilter] = useState<SummaryFilter>("");
  const [alertOnly, setAlertOnly] = useState(false);
  const [model, setModel] = useState("");
  const [zone, setZone] = useState("");
  const [powerFilter, setPowerFilter] = useState<FleetPowerFilter>("all");
  const [occupancy, setOccupancy] = useState<FleetOccupancyFilter>("all");
  const [sort, setSort] = useState<FleetSortKey>("name");

  const [savedView, setSavedView] = useState<FleetViewMode | null>(savedViewMode);
  const [initialView, setInitialView] = useState<FleetViewMode>();
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const [cardPage, setCardPage] = useState(1);
  const [cardPageSize, setCardPageSize] = useState(48);
  const [cardLive, setCardLive] = useState(true);
  const [storedLiveStreams, setLiveStreams] = usePersistentState<LiveStreamChoice>(
    "rlark.stations.liveStreams",
    "all",
  );
  const liveStreams: LiveStreamChoice = (
    LIVE_STREAM_CHOICES as readonly (number | "all")[]
  ).includes(storedLiveStreams)
    ? storedLiveStreams
    : "all";
  const [fps, setFps] = usePersistentState<CameraFps>(
    "rlark.stations.cameraFps",
    DEFAULT_CAMERA_FPS,
  );
  const [wallKeys, setWallKeys] = useState<Set<string>>(new Set());
  const [wallPage, setWallPage] = useState(1);

  const [showAdmissions, setShowAdmissions] = useState(false);
  const [showNodeOperations, setShowNodeOperations] = useState(false);
  const [chosen, setChosen] = useState<Set<string>>(new Set());
  const [openKey, setOpenKey] = useState("");
  useLayoutEffect(() => {
    function syncHardwareLink() {
      setOpenKey(new URLSearchParams(window.location.search).get("hardware") ?? "");
    }
    syncHardwareLink();
    window.addEventListener("popstate", syncHardwareLink);
    return () => window.removeEventListener("popstate", syncHardwareLink);
  }, []);
  const [zoom, setZoom] = useState<StationZoomState>();
  const [toastHost, setToastHost] = useState<HTMLElement | null>(null);
  const confirmHost = useConfirmHost();
  const stopHost = confirmHost ?? toastHost;

  useEffect(() => {
    if (!openKey && !zoom) {
      setToastHost(null);
      return;
    }
    let raf2 = 0;
    const raf1 = window.requestAnimationFrame(() => {
      raf2 = window.requestAnimationFrame(() => {
        setToastHost(
          document.querySelector(
            ".station-detail-dialog[open] > .station-toast-host, .station-camera-dialog[open] .station-toast-host",
          ),
        );
      });
    });
    return () => {
      window.cancelAnimationFrame(raf1);
      window.cancelAnimationFrame(raf2);
    };
  }, [openKey, zoom]);

  useEffect(() => {
    setCardPage(1);
    setWallPage(1);
  }, [phase, search, model, zone, powerFilter, occupancy, alertOnly, sort, clusterID, summaryFilter]);

  const changeView = useCallback((mode: FleetViewMode) => {
    setSavedView(mode);
    try {
      localStorage.setItem(VIEW_STORAGE_KEY, mode);
    } catch {
      /* The current view is still available. */
    }
  }, []);

  const toggleGroup = useCallback((id: string) => {
    setCollapsed((current) => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
    setCardPage(1);
  }, []);

  const choose = useCallback((item: StationItem, checked: boolean) => {
    setChosen((current) => {
      const next = new Set(current);
      if (checked) next.add(selectionKey(item));
      else next.delete(selectionKey(item));
      return next;
    });
  }, []);

  const focusExpander = (item: StationItem) =>
    window.requestAnimationFrame(() =>
      document.getElementById(`station-expand-${item.metadata.namespace}-${item.metadata.name}`)?.focus(),
    );

  const closePanel = (item: StationItem) => {
    const url = new URL(window.location.href);
    if (url.searchParams.has("hardware")) {
      url.searchParams.delete("hardware");
      window.history.replaceState(window.history.state, "", url);
    }
    setOpenKey("");
    focusExpander(item);
  };

  const toggleOpen = (item: StationItem) => {
    const key = keyOf(item);
    if (openKey === key) closePanel(item);
    else setOpenKey(key);
  };

  const openZoom = (
    item: StationItem,
    cameraView: CameraView,
    trigger: HTMLElement,
    context: {
      siteNode?: SiteNode;
      cameraAnnotation?: string;
      zh: boolean;
      camerasAvailable: boolean;
    },
  ) => {
    const cells = cameraCells(
      publishedCameras(context.siteNode?.cameras ?? context.cameraAnnotation),
      context.zh,
      context.camerasAvailable,
    );
    setZoom({ item, view: cameraView, cell: cells.find((cell) => cell.view === cameraView), trigger });
  };

  const closeZoom = () => {
    const trigger = zoom?.trigger;
    setZoom(undefined);
    window.requestAnimationFrame(() => trigger?.focus());
  };

  return {
    filters: {
      clusterID,
      setClusterID,
      phase,
      setPhase,
      search,
      setSearch,
      summaryFilter,
      setSummaryFilter,
      alertOnly,
      setAlertOnly,
      model,
      setModel,
      zone,
      setZone,
      powerFilter,
      setPowerFilter,
      occupancy,
      setOccupancy,
      sort,
      setSort,
    },
    viewState: {
      savedView,
      initialView,
      setInitialView,
      collapsed,
      toggleGroup,
      cardPage,
      setCardPage,
      cardPageSize,
      setCardPageSize,
      cardLive,
      setCardLive,
      liveStreams,
      setLiveStreams,
      fps,
      setFps,
      wallKeys,
      setWallKeys,
      wallPage,
      setWallPage,
      changeView,
    },
    selection: {
      chosen,
      setChosen,
      choose,
    },
    overlays: {
      showAdmissions,
      setShowAdmissions,
      showNodeOperations,
      setShowNodeOperations,
      openKey,
      zoom,
      toastHost,
      stopHost,
      closePanel,
      toggleOpen,
      openZoom,
      closeZoom,
    },
  };
}

export function useStationsViewSync({
  loading,
  siteDataState,
  robotCount,
  savedView,
  initialView,
  setInitialView,
  liveStreams,
  unfolded,
  cardKeys,
  isRobotPlace,
}: {
  loading: boolean;
  siteDataState: "loading" | "ready" | "unavailable";
  robotCount: number;
  savedView: FleetViewMode | null;
  initialView: FleetViewMode | undefined;
  setInitialView: (mode: FleetViewMode) => void;
  liveStreams: LiveStreamChoice;
  unfolded: FleetStation[];
  cardKeys: Set<string>;
  isRobotPlace: (item: StationItem) => boolean;
}): FleetViewMode {
  const view = savedView ?? initialView ?? defaultViewModeForCount(robotCount, null);

  useEffect(() => {
    if (!loading && siteDataState !== "loading" && !initialView) {
      setInitialView(defaultViewModeForCount(robotCount, null));
    }
  }, [loading, siteDataState, initialView, robotCount, setInitialView]);

  const liveLimit = liveStreamLimit(
    liveStreams,
    unfolded.filter((item) => cardKeys.has(keyOf(item)) && isRobotPlace(item)).length,
  );
  useLayoutEffect(() => {
    if (view !== "wall") cameraMediaScheduler.setMaxLiveStreams(liveLimit);
  }, [view, liveLimit]);

  return view;
}
