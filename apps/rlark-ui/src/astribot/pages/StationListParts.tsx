import { Server } from "lucide-react";
import { Fact } from "../components/Fact";
import { NodeName } from "../components/NodeName";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { bilingual } from "../i18n";
import type { CameraFps } from "../lib/cameraRequests";
import { admissionStateLabel } from "../lib/siteNodeDisplay";
import { shortUID, stationPhase } from "../lib/stationDisplay";
import { stationFacts } from "../lib/stationDrawer";
import { StationCard, type StationCardVariant } from "./StationCard";
import { rejoinControl, restartControl } from "./stationCardControls";
import { StationExpander } from "./StationExpander";
import { PhaseStatus } from "./StationFields";
import type { StationView } from "./stationView";
import type { StationActions } from "./useStationsPage";

// The row's name, and under it the node's identity, how it was admitted and who holds the robot.
function InventoryName({
  station: { node, item, siteNode, admission, holder, zh },
  admissionsRead,
}: {
  station: StationView;
  admissionsRead: boolean;
}) {
  const t = bilingual(zh);
  return (
    <div className="station-inv-name">
      <h3>
        <NodeName node={node} />
      </h3>
      <small>
        {siteNode?.identity_verified === "False" && (
          <strong className="is-alert">{t("身份不匹配", "identity mismatch")}</strong>
        )}
        {admission && (
          <span title={admission.reason}>{admissionStateLabel(admission.state, zh)}</span>
        )}
        {!admission && admissionsRead && <span>{t("未用入网码", "No code")}</span>}{" "}
        <code className="inline-code">UID {shortUID(item.spec.nodeUID)}</code>
      </small>
      {holder && <RobotHolderSwitch {...holder} zh={zh} />}
    </div>
  );
}

// Inventory rows: the quiet-list grammar for non-robot nodes — icon, name, a dot status word, mono facts and a chevron.
export function StationInventoryRow({
  station,
  admissionsRead,
}: {
  station: StationView;
  // The join codes were read, so a node without one is known to have none.
  admissionsRead: boolean;
}) {
  const { item, expanded, holder, zh } = station;
  const t = bilingual(zh);
  const facts = stationFacts(item, station.cluster, station.now, zh);
  const phase = stationPhase(item);
  return (
    <div
      className={`station-inv${expanded ? " is-expanded" : ""}${phase === "Retired" ? " is-retired" : ""}`}
    >
      <div className="station-inv-row">
        {holder ? (
          <input
            type="checkbox"
            checked={station.chosen}
            aria-label={`${t("选择", "Select")} ${item.metadata.name}`}
            onChange={(event) => station.onChoose(event.target.checked)}
          />
        ) : (
          <span className="station-inv-icon" aria-hidden="true">
            <Server size={15} />
          </span>
        )}
        <InventoryName station={station} admissionsRead={admissionsRead} />
        <PhaseStatus phase={phase} className="station-inv-status" zh={zh} />
        <dl className="station-inv-facts">
          {facts.slice(0, 3).map((fact) => (
            <Fact key={fact.key} label={fact.label}>
              {fact.value}
            </Fact>
          ))}
        </dl>
        <StationExpander
          station={item}
          expanded={expanded}
          className="station-inv-expand"
          iconSize={16}
          label={expanded ? t("关闭详情", "Close details") : t("展开详情", "Expand details")}
          onToggle={station.onToggle}
        />
      </div>
    </div>
  );
}

export function StationCardItem({
  station,
  actions,
  liveEnabled,
  fps,
  variant,
}: {
  station: StationView;
  actions: StationActions;
  liveEnabled: boolean;
  fps: CameraFps;
  variant: StationCardVariant;
}) {
  const { item, key } = station;
  return (
    <StationCard
      station={item}
      node={station.node}
      labels={station.labels}
      zh={station.zh}
      expanded={station.expanded}
      chosen={station.chosen}
      liveEnabled={liveEnabled}
      fps={fps}
      variant={variant}
      onToggle={station.onToggle}
      onChoose={station.onChoose}
      onZoom={station.onZoom}
      power={{
        pending: actions.power.pending,
        request: actions.power.requests[key],
        press: (action, label) => actions.powerPress(item, action, label),
      }}
      admin={{
        now: station.now,
        siteDataState: station.cardDataState,
        cluster: station.cluster,
        siteNode: station.siteNode,
        cameraReport: station.cameraReport,
        admission: station.admission,
        holderMachine: station.holderMachine,
        powerNote: station.powerNote,
        restart: restartControl(station, actions),
        recheck: {
          pending: actions.recheckKey === key,
          run: () => void actions.recheck(item),
        },
        rejoin: rejoinControl(station, actions),
      }}
    />
  );
}
