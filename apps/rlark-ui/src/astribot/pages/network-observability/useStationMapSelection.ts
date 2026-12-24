import { useRef, useState } from "react";
import type { StationLinkRow } from "./stationMap";
import type { StationMapIDs } from "./stationMapIDs";
import type { StationMapVertex } from "./stationMapLayout";

// path is the node pair chosen on a link; without one the first pair is shown.
type Choice = { kind: "link" | "site"; id: string; path?: string };

export type StationMapSelection = ReturnType<typeof useStationMapSelection>;

/** What is open on the map, and moving the view and the focus with it. */
export function useStationMapSelection(ids: StationMapIDs, links: StationLinkRow[], cards: StationMapVertex[]) {
  const inspectorRef = useRef<HTMLElement>(null);
  const [choice, setChoice] = useState<Choice>();
  // On a narrow page the inspector is under the map, out of sight.
  const revealInspector = () => {
    if (window.matchMedia("(max-width: 1100px)").matches) {
      requestAnimationFrame(() => inspectorRef.current?.scrollIntoView({ block: "nearest" }));
    }
  };
  const showLink = (id: string) => setChoice({ kind: "link", id });
  const selectLink = (id: string) => {
    showLink(id);
    revealInspector();
  };
  const inspectLink = (id: string) => {
    selectLink(id);
    requestAnimationFrame(() => inspectorRef.current?.focus());
  };
  const selectSite = (id: string) => setChoice({ kind: "site", id });
  const selectPath = (path: string) => setChoice({ ...choice!, path });
  // Focus goes to what was open on the map: the list button that may have opened a link is gone by then.
  const close = () => {
    setChoice(undefined);
    const { kind, id } = choice!;
    requestAnimationFrame(() => document.getElementById(ids[kind](id))?.focus());
  };
  return {
    inspectorRef,
    link: choice?.kind === "link" ? links.find(({ edge }) => edge.id === choice.id) : undefined,
    site: choice?.kind === "site" ? cards.find((card) => card.id === choice.id) : undefined,
    path: choice?.path,
    showLink,
    selectLink,
    inspectLink,
    selectSite,
    selectPath,
    close,
  };
}
