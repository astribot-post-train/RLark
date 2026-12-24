import type { KeyboardEvent } from "react";
import { ChevronDown } from "lucide-react";
import type { StationItem } from "../api";
import { NodeName, type NodeRef } from "../components/NodeName";
import { StatusPill } from "../components/StatusPill";
import { bilingual } from "../i18n";
import { shortUID, stationPhase, stationPhaseLabel, stationStatusClass } from "../lib/stationDisplay";
import { stationCardNameID, stationDetailsID, stationExpanderID } from "../lib/stationElementIDs";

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
  const detailsID = stationDetailsID(station);
  const nameID = stationCardNameID(station);
  const expanderID = stationExpanderID(station);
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
      <StatusPill tone={stationStatusClass(phase)}>{stationPhaseLabel(phase, zh)}</StatusPill>
      <button
        id={expanderID} type="button" className="secondary-button station-expand"
        aria-expanded={expanded} aria-controls={detailsID} onClick={onToggle}
      >
        {expanded ? t("收起详情", "Collapse details") : t("展开详情", "Expand details")}
        <ChevronDown size={14} className={expanded ? "is-open" : ""} aria-hidden="true" />
      </button>
    </article>
  );
}
