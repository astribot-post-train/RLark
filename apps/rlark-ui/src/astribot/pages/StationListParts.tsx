import { ChevronDown, Server } from "lucide-react";
import type { StationItem } from "../api";
import { NodeName } from "../components/NodeName";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { bilingual } from "../i18n";
import type { CameraFps } from "../lib/cameras";
import { outstandingRestart, restartPhaseLabel, type NodeRestartOutstanding } from "../lib/nodeRestart";
import { rejoinBusy, rejoinObservation } from "../lib/robotRejoinTask";
import { admissionStateLabel, machineModel } from "../lib/siteNodeDisplay";
import {
  shortUID,
  stationPhase,
  stationPhaseLabel,
  stationStatusClass,
} from "../lib/stationDisplay";
import { stationFacts } from "../lib/stationDrawer";
import { stationDetailsID, stationExpanderID } from "../lib/stationElementIDs";
import { StationCard, type StationCardVariant } from "./StationCard";
import type { StationRestart } from "./StationTileActions";
import type { StationRejoinControl } from "./StationTileRecovery";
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

function InventoryExpander({
  item,
  expanded,
  zh,
  onToggle,
}: {
  item: StationItem;
  expanded: boolean;
  zh: boolean;
  onToggle: () => void;
}) {
  const t = bilingual(zh);
  const label = expanded ? t("关闭详情", "Close details") : t("展开详情", "Expand details");
  return (
    <button
      id={stationExpanderID(item)}
      type="button"
      className="station-inv-expand"
      aria-expanded={expanded}
      aria-haspopup="dialog"
      aria-controls={stationDetailsID(item)}
      aria-label={label}
      title={label}
      onClick={onToggle}
    >
      <ChevronDown size={16} className={expanded ? "is-open" : ""} aria-hidden="true" />
    </button>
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
        <span className={`station-inv-status status ${stationStatusClass(phase)}`}>
          <i />
          {stationPhaseLabel(phase, zh)}
        </span>
        <dl className="station-inv-facts">
          {facts.slice(0, 3).map((fact) => (
            <div key={fact.key}>
              <dt>{fact.label}</dt>
              <dd>{fact.value}</dd>
            </div>
          ))}
        </dl>
        <InventoryExpander item={item} expanded={expanded} zh={zh} onToggle={station.onToggle} />
      </div>
    </div>
  );
}

function blockedRestartText({ request, phase, why }: NodeRestartOutstanding, zh: boolean) {
  const t = bilingual(zh);
  const phaseText = restartPhaseLabel(phase, zh);
  const reason = why && t(`：${why}`, `: ${why}`);
  return t(
    `节点上已有未完成的重启请求 ${request}（${phaseText}）${reason}。等它结束后再提交新的请求。`,
    `The Node already carries an unfinished restart request ${request} (${phaseText})${reason}. Wait for it to finish before asking again.`,
  );
}

// Only an S1U has a whole-machine restart: the tuner that acts on the request is its Addon's.
function restartControl(
  { item, key, labels, restartObservation: observation, zh }: StationView,
  { restart, restartPress }: StationActions,
): StationRestart | undefined {
  const isS1U = machineModel(labels).toLowerCase() === "s1u";
  if (item.spec.retired || !isS1U) return undefined;

  const request = restart.requests[key];
  // A request of this page speaks for itself; one that another page wrote blocks a second.
  const outstanding = request ? undefined : outstandingRestart(observation);
  const beingSent = request
    ? request.phase === "sending"
    : restart.activeLabel === item.metadata.name;
  return {
    available: stationPhase(item) === "Bound",
    pending: restart.pending && beingSent,
    blocked: outstanding && blockedRestartText(outstanding, zh),
    request,
    outstanding,
    observation,
    start: () => void restartPress(item),
  };
}

function rejoinControl({ item, key, zh }: StationView, actions: StationActions): StationRejoinControl {
  const task = actions.rejoinTasks[key];
  return {
    liveKey: key,
    notice: actions.rejoinNotice[key],
    pending: rejoinBusy(task),
    task: task && rejoinObservation(task, zh),
    reason: bilingual(zh)(
      "已入网的机器人按原 Machine 与 NodeClass 配置提交重接，不输入 SSH 口令。其他情况只说明原因并给出人工入口，不会新建记录。",
      "A robot that already joined submits a rejoin with its Machine and NodeClass configuration, and no SSH password. Any other case only explains why and offers the manual entry. No record is created.",
    ),
    press: () => actions.submitRobotRejoin(item, key),
    manual: () => actions.manualRobotRejoin(item),
  };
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
  const { item, key, zh } = station;
  return (
    <StationCard
      holderMachine={station.holderMachine}
      station={item}
      cluster={station.cluster}
      node={station.node}
      siteNode={station.siteNode}
      cameraReport={station.cameraReport}
      admission={station.admission}
      labels={station.labels}
      powerNote={station.powerNote}
      siteDataState={station.cardDataState}
      now={station.now}
      zh={zh}
      expanded={station.expanded}
      liveEnabled={liveEnabled}
      fps={fps}
      chosen={station.chosen}
      power={{
        pending: actions.power.pending,
        request: actions.power.requests[key],
        press: (action, label) => actions.powerPress(item, action, label),
      }}
      restart={restartControl(station, actions)}
      recheck={{
        pending: actions.recheckKey === key,
        run: () => void actions.recheck(item),
      }}
      rejoin={rejoinControl(station, actions)}
      variant={variant}
      onToggle={station.onToggle}
      onChoose={station.onChoose}
      onZoom={station.onZoom}
    />
  );
}
