import { ChevronDown, Server } from "lucide-react";
import type { StationItem } from "../api";
import { NodeName, type NodeRef } from "../components/NodeName";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { bilingual } from "../i18n";
import { outstandingRestart, restartPhaseLabel, type NodeRestartOutstanding } from "../lib/nodeRestart";
import { rejoinBusy, rejoinObservation } from "../lib/robotRejoinTask";
import { admissionStateLabel, machineModel, type NodeAdmission } from "../lib/siteNodeDisplay";
import {
  shortUID,
  stationPhase,
  stationPhaseLabel,
  stationStatusClass,
} from "../lib/stationDisplay";
import { stationFacts } from "../lib/stationDrawer";
import { stationDetailsID, stationExpanderID } from "../lib/stationElementIDs";
import { keyOf, selectionKey } from "../lib/stationKeys";
import { StationCard, type StationCardVariant } from "./StationCard";
import type { StationRestart } from "./StationTileActions";
import type { StationsPageModel } from "./useStationsPage";

interface StationPartProps {
  page: StationsPageModel;
  item: StationItem;
}

// The row's name, and under it the node's identity, how it was admitted and who holds the robot.
function InventoryName({
  node,
  uid,
  identityMismatch,
  admission,
  admissionsRead,
  holder,
  zh,
}: {
  node: NodeRef;
  uid: string;
  identityMismatch: boolean;
  admission?: NodeAdmission;
  // The join codes were read, so a node without one is known to have none.
  admissionsRead: boolean;
  holder: ReturnType<StationsPageModel["holderOf"]>;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <div className="station-inv-name">
      <h3>
        <NodeName node={node} />
      </h3>
      <small>
        {identityMismatch && (
          <strong className="is-alert">{t("身份不匹配", "identity mismatch")}</strong>
        )}
        {admission && (
          <span title={admission.reason}>{admissionStateLabel(admission.state, zh)}</span>
        )}
        {!admission && admissionsRead && <span>{t("未用入网码", "No code")}</span>}{" "}
        <code className="inline-code">UID {shortUID(uid)}</code>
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
export function StationInventoryRow({ page, item }: StationPartProps) {
  const { admissions, data, fleet, selection, overlayState, zh } = page;
  const t = bilingual(zh);
  const expanded = overlayState.openKey === keyOf(item);
  const facts = stationFacts(item, page.clusterOf(item), data.now, zh);
  const phase = stationPhase(item);
  return (
    <div
      className={`station-inv${expanded ? " is-expanded" : ""}${phase === "Retired" ? " is-retired" : ""}`}
    >
      <div className="station-inv-row">
        {fleet.isHolderItem(item) ? (
          <input
            type="checkbox"
            checked={selection.chosen.has(selectionKey(item))}
            aria-label={`${t("选择", "Select")} ${item.metadata.name}`}
            onChange={(event) => selection.choose(item, event.target.checked)}
          />
        ) : (
          <span className="station-inv-icon" aria-hidden="true">
            <Server size={15} />
          </span>
        )}
        <InventoryName
          node={data.nodeOf(item)}
          uid={item.spec.nodeUID}
          identityMismatch={data.siteNodeOf(item)?.identity_verified === "False"}
          admission={page.admissionOf(item)}
          admissionsRead={overlayState.showAdmissions && !admissions.admissionsLoading}
          holder={page.holderOf(item)}
          zh={zh}
        />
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
        <InventoryExpander
          item={item}
          expanded={expanded}
          zh={zh}
          onToggle={() => overlayState.toggleOpen(item)}
        />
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
function restartControl(page: StationsPageModel, item: StationItem): StationRestart | undefined {
  const { fleet, zh } = page;
  const { restart, restartPress } = page.actions;
  const isS1U = machineModel(fleet.labelsOf(item)).toLowerCase() === "s1u";
  if (item.spec.retired || !isS1U) return undefined;

  const request = restart.requests[keyOf(item)];
  const observation = fleet.restartObservationOf(item);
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

export function StationCardItem({
  page,
  item,
  variant,
}: StationPartProps & { variant: StationCardVariant }) {
  const { actions, data, fleet, overlayState, selection, viewState, zh } = page;
  const t = bilingual(zh);
  const key = keyOf(item);
  const cameraReport = page.cameraReportOf(item);
  const rejoinTask = actions.rejoinTasks[key];
  return (
    <StationCard
      holderMachine={page.holderMachines[item.metadata.name]}
      station={item}
      cluster={page.clusterOf(item)}
      node={data.nodeOf(item)}
      siteNode={data.siteNodeOf(item)}
      cameraReport={cameraReport}
      admission={page.admissionOf(item)}
      labels={fleet.labelsOf(item)}
      powerNote={fleet.powerNoteOf(key)}
      siteDataState={page.publicInventory && cameraReport ? "ready" : data.siteDataStateOf(item)}
      now={data.now}
      zh={zh}
      expanded={overlayState.openKey === key}
      liveEnabled={viewState.cardLive}
      fps={viewState.fps}
      chosen={selection.chosen.has(selectionKey(item))}
      power={{
        pending: actions.power.pending,
        request: actions.power.requests[key],
        press: (action, label) => actions.powerPress(item, action, label),
      }}
      restart={restartControl(page, item)}
      recheck={{
        pending: actions.recheckKey === key,
        run: () => void actions.recheck(item),
      }}
      rejoin={{
        liveKey: key,
        notice: actions.rejoinNotice[key],
        pending: rejoinBusy(rejoinTask),
        task: rejoinTask && rejoinObservation(rejoinTask, zh),
        reason: t(
          "已入网的机器人按原 Machine 与 NodeClass 配置提交重接，不输入 SSH 口令。其他情况只说明原因并给出人工入口，不会新建记录。",
          "A robot that already joined submits a rejoin with its Machine and NodeClass configuration, and no SSH password. Any other case only explains why and offers the manual entry. No record is created.",
        ),
        press: () => actions.submitRobotRejoin(item, key),
        manual: () => actions.manualRobotRejoin(item),
      }}
      variant={variant}
      onToggle={() => overlayState.toggleOpen(item)}
      onChoose={(checked) => selection.choose(item, checked)}
      onZoom={(camera, trigger) => page.openZoom(item, camera, trigger)}
    />
  );
}
