import { useEffect, useLayoutEffect, useState } from "react";
import type { StationItem } from "../api";
import { useConfirmHost } from "../components/ConfirmDialog";
import {
  cameraCells,
  publishedCameras,
  type CameraCell,
  type CameraView,
} from "../lib/cameras";
import type { SiteNode } from "../lib/siteNodeDisplay";
import { stationExpanderID } from "../lib/stationElementIDs";
import { keyOf } from "../lib/stationKeys";

interface StationZoomState {
  item: StationItem;
  view: CameraView;
  cell?: CameraCell;
  trigger: HTMLElement;
}

// The station whose detail is open; the address names it as ?hardware=<key> when it was opened from a link.
function useOpenStationKey() {
  const [openKey, setOpenKey] = useState("");
  useLayoutEffect(() => {
    function syncHardwareLink() {
      setOpenKey(new URLSearchParams(window.location.search).get("hardware") ?? "");
    }
    syncHardwareLink();
    window.addEventListener("popstate", syncHardwareLink);
    return () => window.removeEventListener("popstate", syncHardwareLink);
  }, []);
  return [openKey, setOpenKey] as const;
}

function dropHardwareLink() {
  const url = new URL(window.location.href);
  if (!url.searchParams.has("hardware")) return;
  url.searchParams.delete("hardware");
  window.history.replaceState(window.history.state, "", url);
}

// The camera shown large; closing it gives the focus back to what opened it.
function useStationZoom() {
  const [zoom, setZoom] = useState<StationZoomState>();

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
      publishedCameras(context.cameraAnnotation ?? context.siteNode?.cameras),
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

  return { zoom, openZoom, closeZoom };
}

// The toasts' place in the open dialog, which is in the document two frames after the state changed.
function useToastHost(openKey: string, zoom: StationZoomState | undefined) {
  const [toastHost, setToastHost] = useState<HTMLElement | null>(null);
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
  return toastHost;
}

const focusExpander = (item: StationItem) =>
  window.requestAnimationFrame(() =>
    document.getElementById(stationExpanderID(item))?.focus(),
  );

export function useStationOverlays() {
  const [showAdmissions, setShowAdmissions] = useState(false);
  const [showNodeOperations, setShowNodeOperations] = useState(false);
  const [openKey, setOpenKey] = useOpenStationKey();
  const { zoom, openZoom, closeZoom } = useStationZoom();
  const toastHost = useToastHost(openKey, zoom);
  const confirmHost = useConfirmHost();
  const stopHost = confirmHost ?? toastHost;

  const closePanel = (item: StationItem) => {
    dropHardwareLink();
    setOpenKey("");
    focusExpander(item);
  };

  const toggleOpen = (item: StationItem) => {
    const key = keyOf(item);
    if (openKey === key) closePanel(item);
    else setOpenKey(key);
  };

  return {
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
  };
}
