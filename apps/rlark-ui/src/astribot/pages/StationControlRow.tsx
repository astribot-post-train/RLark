import type { KeyboardEvent } from "react";
import type { StationItem } from "../api";
import { NodeName, type NodeRef } from "../components/NodeName";
import { bilingual } from "../i18n";
import { shortUID, stationPhase, stationPhaseLabel, stationStatusClass } from "../lib/stationDisplay";
import { stationCardNameID } from "../lib/stationElementIDs";
import { StationExpander } from "./StationExpander";

// A cluster's control plane: a name, a phase and the details entry, without a robot's pictures and controls.
export function StationControlRow({
  station, node, zh, expanded, onToggle, onKeyDown,
}: {
  station: StationItem;
  node: NodeRef;
  zh: boolean;
  expanded: boolean;
  onToggle: () => void;
  onKeyDown: (event: KeyboardEvent<HTMLElement>) => void;
}) {
  const t = bilingual(zh);
  const phase = stationPhase(station);
  const nameID = stationCardNameID(station);
  return (
    <article
      className={`station-control-row${expanded ? " is-expanded" : ""}`}
      aria-labelledby={nameID}
      onKeyDown={onKeyDown}
    >
      <div className="station-control-name">
        <h3 id={nameID}><NodeName node={node} /></h3>
        <small>{t("控制面", "Control plane")} · UID {shortUID(station.spec.nodeUID)}</small>
      </div>
      <span className={`status ${stationStatusClass(phase)}`}><i />{stationPhaseLabel(phase, zh)}</span>
      <StationExpander
        station={station} expanded={expanded} className="secondary-button station-expand" iconSize={14}
        onToggle={onToggle}
      >
        {expanded ? t("收起详情", "Collapse details") : t("展开详情", "Expand details")}
      </StationExpander>
    </article>
  );
}
