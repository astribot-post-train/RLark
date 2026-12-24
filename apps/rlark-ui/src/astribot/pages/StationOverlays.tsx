import type { ReactNode, Ref } from "react";
import { createPortal } from "react-dom";
import { AlertTriangle, Check } from "lucide-react";
import { BatchProgressPanel } from "../components/BatchProgressPanel";
import { RobotStopButton } from "../components/RobotControls";
import { bilingual } from "../i18n";
import { stationDetailsID } from "../lib/stationElementIDs";
import { CameraPreviewDialog } from "./CameraPreviewDialog";
import { StationDetailDialog } from "./StationDetailDialog";
import { StationDetailPanel } from "./StationDetailPanel";
import type { StationActions, StationsPageModel, StationView } from "./useStationsPage";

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
  station,
  actions,
  readError,
  cameraActive,
  toastHost,
  onClose,
  onRefresh,
}: {
  station: StationView;
  actions: StationActions;
  // Why the page could not be read last time.
  readError: string;
  cameraActive: boolean;
  toastHost: Ref<HTMLDivElement>;
  onClose: () => void;
  onRefresh: () => void;
}) {
  const { item, key } = station;
  const { actionError, admissionPending } = actions;
  return (
    <StationDetailDialog labelledBy={`${stationDetailsID(item)}-title`} toastHost={toastHost} onClose={onClose}>
      <StationDetailPanel
        key={`panel-${key}`}
        station={item}
        cluster={station.cluster}
        siteNode={station.siteNode}
        admission={station.admission}
        hasNode={station.hasNode}
        labels={station.labels}
        powerNote={station.powerNote}
        repairNote={station.repairNote}
        siteDataState={station.siteDataState}
        refreshError={actionError?.key === key ? actionError.message : readError}
        now={station.now}
        zh={station.zh}
        deleting={actions.deletePending === key}
        admissionPending={admissionPending?.key === key ? admissionPending.kind : ""}
        cameraActive={cameraActive}
        onPower={(action, label) => actions.powerPress(item, action, label)}
        onDismiss={onClose}
        onDelete={() => void actions.removeRecord(item)}
        onReissue={() => void actions.actAdmission(item, "reissue")}
        onRevoke={() => void actions.actAdmission(item, "revoke")}
        onRefresh={() => {
          actions.setActionError(undefined);
          onRefresh();
        }}
        onZoom={station.onZoom}
      />
    </StationDetailDialog>
  );
}

// The dialogs, the toasts and the page's stop. An open dialog covers the page, so what must stay in reach moves
// into the dialog's own hosts.
export function StationOverlays({ page }: { page: StationsPageModel }) {
  const { actions, data, detail, overlayState, viewState, zh } = page;
  const { zoom, toastHost, stopHost } = overlayState;
  const { heldRobots } = page.fleet;
  const { power, restart } = actions;
  const { fps } = viewState;
  const inToastHost = (toast: ReactNode) => (toastHost ? createPortal(toast, toastHost) : toast);
  // The batch panel tells a batch's progress on the bare page; under a dialog the toast does.
  const batchPanelHidden = !power.batch || detail || zoom;
  const stopAll = (
    <div className="stations-stop-all">
      <RobotStopButton robots={heldRobots} zh={zh} all />
    </div>
  );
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
          toastHost={overlayState.setZoomToastHost}
          onDismiss={overlayState.closeZoom}
        />
      )}
      {detail && (
        <StationDetail
          station={detail}
          actions={actions}
          readError={data.error}
          cameraActive={!zoom}
          toastHost={overlayState.setDetailToastHost}
          onClose={() => overlayState.closePanel(detail.item)}
          onRefresh={() => void data.load()}
        />
      )}
      {heldRobots.length > 0 && (stopHost ? createPortal(stopAll, stopHost) : stopAll)}
      {!detail && !zoom && (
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
      {(power.pending || power.message) &&
        batchPanelHidden &&
        inToastHost(<PowerToast power={power} inDialog={Boolean(toastHost)} zh={zh} />)}
      {(restart.pending || restart.message) &&
        inToastHost(<RestartToast restart={restart} inDialog={Boolean(toastHost)} zh={zh} />)}
    </>
  );
}
