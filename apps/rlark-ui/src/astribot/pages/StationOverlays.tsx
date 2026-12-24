import type { Ref } from "react";
import { createPortal } from "react-dom";
import { AlertTriangle, Check } from "lucide-react";
import { BatchProgressPanel } from "../components/BatchProgressPanel";
import { RobotStopButton } from "../components/RobotControls";
import { bilingual } from "../i18n";
import type { CameraFps } from "../lib/cameraRequests";
import type { ControlledRobot } from "../lib/controlledRobot";
import { stationDetailsID } from "../lib/stationElementIDs";
import { CameraPreviewDialog } from "./CameraPreviewDialog";
import { StationDetailDialog } from "./StationDetailDialog";
import { StationDetailPanel } from "./StationDetailPanel";
import type { StationRecordControl } from "./StationDetailHeader";
import type { StationView } from "./stationView";
import type { useStationOverlays } from "./useStationOverlays";
import type { StationActions } from "./useStationsPage";

function OperationToast({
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
  const answerTitle = state.failed ? failedTitle : sentTitle;
  return (
    <div
      className={`stations-power-toast${inDialog ? " stations-power-toast-in-dialog" : ""}${state.failed ? " is-error" : ""}`}
      role={state.failed ? "alert" : "status"}
    >
      <span
        className={`stations-power-toast-icon${state.pending ? " is-pending" : ""}`}
        aria-hidden="true"
      >
        {state.pending && <span className="stations-power-spinner" />}
        {!state.pending && (state.failed ? <AlertTriangle size={16} /> : <Check size={16} />)}
      </span>
      <div className="stations-power-toast-copy">
        <strong>{state.pending ? pendingTitle : answerTitle}</strong>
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

type ToastProps<Name extends "power" | "restart"> = Pick<StationActions, Name> & {
  inDialog: boolean;
  zh: boolean;
};

function PowerToast({ power, inDialog, zh }: ToastProps<"power">) {
  const t = bilingual(zh);
  return (
    <OperationToast
      state={power}
      inDialog={inDialog}
      pendingTitle={t(
        `正在下发：${power.activeLabel || "命令"}`,
        `Sending: ${power.activeLabel || "command"}`,
      )}
      pendingBody={t("请稍候，命令正在发送…", "Sending the command…")}
      failedTitle={t("操作失败", "Action failed")}
      sentTitle={t("操作已下发", "Action sent")}
      zh={zh}
    />
  );
}

function RestartToast({ restart, inDialog, zh }: ToastProps<"restart">) {
  const t = bilingual(zh);
  return (
    <OperationToast
      state={restart}
      inDialog={inDialog}
      pendingTitle={t(
        `正在提交整机重启：${restart.activeLabel || "节点"}`,
        `Submitting the restart: ${restart.activeLabel || "Node"}`,
      )}
      pendingBody={t(
        "请稍候，正在确认节点身份并写入重启请求…",
        "Confirming the Node's identity and writing the restart request…",
      )}
      failedTitle={t("整机重启未提交", "Restart not submitted")}
      sentTitle={t("整机重启已提交", "Restart submitted")}
      zh={zh}
    />
  );
}

function StationDetail({
  view,
  actions,
  readError,
  covered,
  toastHost,
  onClose,
  onRefresh,
}: {
  view: StationView;
  actions: StationActions;
  // Why the page could not be read last time.
  readError: string;
  // Whether a camera is shown large over the details.
  covered: boolean;
  toastHost: Ref<HTMLDivElement>;
  onClose: () => void;
  onRefresh: () => void;
}) {
  const { item, key } = view;
  const { actionError, admissionPending } = actions;
  const record: StationRecordControl = {
    deleting: actions.deletePending === key,
    admissionPending: admissionPending?.key === key ? admissionPending.kind : "",
    onReissue: () => void actions.actAdmission(item, "reissue"),
    onRevoke: () => void actions.actAdmission(item, "revoke"),
    onDelete: () => void actions.removeRecord(item),
  };
  return (
    <StationDetailDialog
      labelledBy={`${stationDetailsID(item)}-title`}
      covered={covered}
      toastHost={toastHost}
      onClose={onClose}
    >
      <StationDetailPanel
        key={`panel-${key}`}
        view={view}
        record={record}
        refreshError={actionError?.key === key ? actionError.message : readError}
        cameraActive={!covered}
        onPower={(action, label) => actions.powerPress(item, action, label)}
        onDismiss={onClose}
        onRefresh={() => {
          actions.setActionError(undefined);
          onRefresh();
        }}
      />
    </StationDetailDialog>
  );
}

// The page's toasts. An open dialog covers the page, so they move into the dialog's own host.
function OperationToasts({
  actions: { power, restart },
  host,
  batchPanelShown,
  zh,
}: {
  actions: StationActions;
  host: HTMLElement | null;
  // The batch panel tells a batch's progress on the bare page; under a dialog the toast does.
  batchPanelShown: boolean;
  zh: boolean;
}) {
  const inDialog = Boolean(host);
  const toasts = (
    <>
      {(power.pending || power.message) && !batchPanelShown && (
        <PowerToast power={power} inDialog={inDialog} zh={zh} />
      )}
      {(restart.pending || restart.message) && (
        <RestartToast restart={restart} inDialog={inDialog} zh={zh} />
      )}
    </>
  );
  return host ? createPortal(toasts, host) : toasts;
}

// The page's stop, which stays in reach under an open dialog by moving into the dialog's own host.
function StopAll({ robots, host, zh }: { robots: ControlledRobot[]; host: HTMLElement | null; zh: boolean }) {
  const stopAll = (
    <div className="stations-stop-all">
      <RobotStopButton robots={robots} zh={zh} all />
    </div>
  );
  return host ? createPortal(stopAll, host) : stopAll;
}

// What lies over the page: the dialogs, the toasts and the stop.
export function StationOverlays({
  detail,
  actions,
  overlays,
  heldRobots,
  fps,
  readError,
  zh,
  onRefresh,
}: {
  detail?: StationView;
  actions: StationActions;
  overlays: ReturnType<typeof useStationOverlays>;
  heldRobots: ControlledRobot[];
  fps: CameraFps;
  readError: string;
  zh: boolean;
  onRefresh: () => void;
}) {
  const { zoom, toastHost, stopHost } = overlays;
  const { power } = actions;
  const barePage = !detail && !zoom;
  return (
    <>
      {zoom && (
        <CameraPreviewDialog
          node={zoom.item.metadata.name}
          namespace={zoom.item.metadata.namespace}
          view={zoom.view}
          cell={zoom.cell}
          zh={zh}
          fps={fps}
          toastHost={overlays.setZoomToastHost}
          onDismiss={overlays.closeZoom}
        />
      )}
      {detail && (
        <StationDetail
          view={detail}
          actions={actions}
          readError={readError}
          covered={Boolean(zoom)}
          toastHost={overlays.setDetailToastHost}
          onClose={() => overlays.closePanel(detail.item)}
          onRefresh={onRefresh}
        />
      )}
      {heldRobots.length > 0 && <StopAll robots={heldRobots} host={stopHost} zh={zh} />}
      {barePage && (
        <BatchProgressPanel
          batch={power.batch}
          retryFailed={power.retryFailed}
          dismissBatch={() => {
            power.dismissBatch();
            power.clear();
          }}
          zh={zh}
        />
      )}
      <OperationToasts
        actions={actions}
        host={toastHost}
        batchPanelShown={barePage && Boolean(power.batch)}
        zh={zh}
      />
    </>
  );
}
