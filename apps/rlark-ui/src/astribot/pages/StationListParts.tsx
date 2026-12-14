import type { ComponentProps, ReactNode } from "react";
import { AlertTriangle, Check, ChevronDown, Server } from "lucide-react";
import type { ClusterSummary } from "../../types";
import type { StationItem } from "../api";
import { NodeName } from "../components/NodeName";
import type { NodeRestartRequest } from "../components/useNodeRestart";
import { bilingual } from "../i18n";
import type { CameraFps } from "../lib/cameras";
import {
  outstandingRestart,
  restartPhaseLabel,
  type NodeRestartObservation,
} from "../lib/nodeRestart";
import { rejoinBusy, rejoinObservation, type RobotRejoinCardState } from "../lib/robotRejoinTask";
import {
  admissionStateLabel,
  machineModel,
  type NodeAdmission,
  type SiteNode,
} from "../lib/siteNodeDisplay";
import {
  shortUID,
  stationPhase,
  stationPhaseLabel,
  stationStatusClass,
} from "../lib/stationDisplay";
import { stationFacts } from "../lib/stationDrawer";
import type { FleetStation } from "../lib/stationFleet";
import { StationCard, type StationCardVariant } from "./StationCard";
import { keyOf } from "./useStationsData";

export interface FleetGroup {
  id: string;
  name: string;
  items: FleetStation[];
  online: number;
  alerts: number;
}

export type StationCardActions = Pick<
  ComponentProps<typeof StationCard>,
  "onToggle" | "onChoose" | "onZoom"
> & {
  press: ComponentProps<typeof StationCard>["power"]["press"];
  start: () => void;
  run: () => void;
};

export function OperationToast({
  state,
  inDialog,
  pendingTitle,
  pendingBody,
  failedTitle,
  sentTitle,
  zh,
}: {
  state: { pending: boolean; failed: boolean; message: string; clear: () => void };
  inDialog: boolean;
  pendingTitle: string;
  pendingBody: string;
  failedTitle: string;
  sentTitle: string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const title = state.pending ? pendingTitle : state.failed ? failedTitle : sentTitle;
  return (
    <div
      className={`stations-power-toast${inDialog ? " stations-power-toast-in-dialog" : ""}${state.failed ? " is-error" : ""}`}
      role={state.failed ? "alert" : "status"}
    >
      <span
        className={`stations-power-toast-icon${state.pending ? " is-pending" : ""}`}
        aria-hidden="true"
      >
        {state.pending ? (
          <span className="stations-power-spinner" />
        ) : state.failed ? (
          <AlertTriangle size={16} />
        ) : (
          <Check size={16} />
        )}
      </span>
      <div className="stations-power-toast-copy">
        <strong>{title}</strong>
        <p>{state.pending ? pendingBody : state.message}</p>
      </div>
      {!state.pending && (
        <button
          type="button"
          className="stations-power-toast-close"
          onClick={state.clear}
          aria-label={t("关闭", "Dismiss")}
        >
          ×
        </button>
      )}
    </div>
  );
}

// Inventory rows: the quiet-list grammar for non-robot nodes — icon, name, a dot status word, mono facts and a chevron.
export function StationInventoryRow({
  item,
  cluster,
  node,
  siteNode,
  admission,
  showAdmissions,
  admissionsLoading,
  isHolder,
  chosen,
  expanded,
  holderSwitch,
  now,
  zh,
  onChoose,
  onToggle,
}: {
  item: StationItem;
  cluster?: ClusterSummary;
  node: { metadata: { name: string; annotations?: Record<string, string> } };
  siteNode?: SiteNode;
  admission?: NodeAdmission;
  showAdmissions: boolean;
  admissionsLoading: boolean;
  isHolder: boolean;
  chosen: boolean;
  expanded: boolean;
  holderSwitch: ReactNode;
  now: number;
  zh: boolean;
  onChoose: (checked: boolean) => void;
  onToggle: () => void;
}) {
  const t = bilingual(zh);
  const facts = stationFacts(item, cluster, now, zh);
  const phase = stationPhase(item);
  const identityOff = siteNode?.identity_verified === "False";
  const detailsID = `station-details-${item.metadata.namespace}-${item.metadata.name}`;
  const toggleLabel = expanded ? t("关闭详情", "Close details") : t("展开详情", "Expand details");
  return (
    <div
      className={`station-inv${expanded ? " is-expanded" : ""}${phase === "Retired" ? " is-retired" : ""}`}
    >
      <div className="station-inv-row">
        {isHolder ? (
          <input
            type="checkbox"
            checked={chosen}
            aria-label={`${t("选择", "Select")} ${item.metadata.name}`}
            onChange={(event) => onChoose(event.target.checked)}
          />
        ) : (
          <span className="station-inv-icon" aria-hidden="true">
            <Server size={15} />
          </span>
        )}
        <div className="station-inv-name">
          <h3>
            <NodeName node={node} />
          </h3>
          <small>
            {identityOff ? (
              <strong className="is-alert">{t("身份不匹配", "identity mismatch")}</strong>
            ) : null}
            {admission ? (
              <span title={admission.reason}>{admissionStateLabel(admission.state, zh)}</span>
            ) : showAdmissions && !admissionsLoading ? (
              <span>{t("未用入网码", "No code")}</span>
            ) : null}{" "}
            <code className="inline-code">UID {shortUID(item.spec.nodeUID)}</code>
          </small>
          {holderSwitch}
        </div>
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
        <button
          id={`station-expand-${item.metadata.namespace}-${item.metadata.name}`}
          type="button"
          className="station-inv-expand"
          aria-expanded={expanded}
          aria-haspopup="dialog"
          aria-controls={detailsID}
          aria-label={toggleLabel}
          title={toggleLabel}
          onClick={onToggle}
        >
          <ChevronDown size={16} className={expanded ? "is-open" : ""} aria-hidden="true" />
        </button>
      </div>
    </div>
  );
}

export function StationCardItem({
  item,
  variant,
  holderMachine,
  cluster,
  node,
  siteNode,
  cameraReport,
  admission,
  labels,
  powerNote,
  siteDataState,
  now,
  zh,
  expanded,
  liveEnabled,
  fps,
  chosen,
  actions,
  powerPending,
  powerRequest,
  restartPending,
  restartActiveLabel,
  restartRequest,
  restartObservation,
  recheckPending,
  rejoinNotice,
  rejoinTask,
  onSubmitRejoin,
  onManualRejoin,
}: {
  item: StationItem;
  variant: StationCardVariant;
  holderMachine?: ComponentProps<typeof StationCard>["holderMachine"];
  cluster?: ClusterSummary;
  node: ComponentProps<typeof StationCard>["node"];
  siteNode?: SiteNode;
  cameraReport?: string;
  admission?: NodeAdmission;
  labels?: Record<string, string>;
  powerNote?: string;
  siteDataState: "loading" | "ready" | "unavailable";
  now: number;
  zh: boolean;
  expanded: boolean;
  liveEnabled: boolean;
  fps: CameraFps;
  chosen: boolean;
  actions: StationCardActions;
  powerPending: boolean;
  powerRequest?: ComponentProps<typeof StationCard>["power"]["request"];
  restartPending: boolean;
  restartActiveLabel: string;
  restartRequest?: NodeRestartRequest;
  restartObservation: NodeRestartObservation;
  recheckPending: boolean;
  rejoinNotice?: string;
  rejoinTask?: RobotRejoinCardState;
  onSubmitRejoin: () => void;
  onManualRejoin: () => void;
}) {
  const t = bilingual(zh);
  const key = keyOf(item);
  const rejoinPending = rejoinBusy(rejoinTask);
  const rejoinCard = rejoinTask ? rejoinObservation(rejoinTask, zh) : undefined;
  const outstanding = outstandingRestart(restartObservation);
  const isS1U = !item.spec.retired && machineModel(labels).toLowerCase() === "s1u";
  const restartAvailable = stationPhase(item) === "Bound" && isS1U;
  const restartBlocked =
    !restartRequest && outstanding
      ? t(
          `节点上已有未完成的重启请求 ${outstanding.request}（${restartPhaseLabel(outstanding.phase, zh)}）${outstanding.why ? `：${outstanding.why}` : ""}。等它结束后再提交新的请求。`,
          `The Node already carries an unfinished restart request ${outstanding.request} (${restartPhaseLabel(outstanding.phase, zh)})${outstanding.why ? `: ${outstanding.why}` : ""}. Wait for it to finish before asking again.`,
        )
      : undefined;

  return (
    <StationCard
      holderMachine={holderMachine}
      station={item}
      cluster={cluster}
      node={node}
      siteNode={siteNode}
      cameraReport={cameraReport}
      admission={admission}
      labels={labels}
      powerNote={powerNote}
      siteDataState={siteDataState}
      now={now}
      zh={zh}
      expanded={expanded}
      liveEnabled={liveEnabled}
      fps={fps}
      chosen={chosen}
      power={{ pending: powerPending, press: actions.press, request: powerRequest }}
      restart={
        isS1U
          ? {
              available: restartAvailable,
              pending:
                restartPending &&
                (restartRequest
                  ? restartRequest.phase === "sending"
                  : restartActiveLabel === item.metadata.name),
              blocked: restartBlocked,
              request: restartRequest,
              outstanding: restartRequest ? undefined : outstanding,
              observation: restartObservation,
              start: actions.start,
            }
          : undefined
      }
      recheck={{ pending: recheckPending, run: actions.run }}
      rejoin={{
        liveKey: key,
        notice: rejoinNotice,
        pending: rejoinPending,
        task: rejoinCard,
        reason: t(
          "已入网的机器人按原 Machine 与 NodeClass 配置提交重接，不输入 SSH 口令。其他情况只说明原因并给出人工入口，不会新建记录。",
          "A robot that already joined submits a rejoin with its Machine and NodeClass configuration, and no SSH password. Any other case only explains why and offers the manual entry. No record is created.",
        ),
        press: onSubmitRejoin,
        manual: onManualRejoin,
      }}
      variant={variant}
      onToggle={actions.onToggle}
      onChoose={actions.onChoose}
      onZoom={actions.onZoom}
    />
  );
}
