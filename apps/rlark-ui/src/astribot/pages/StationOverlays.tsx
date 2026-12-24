import type { ReactNode } from "react";
import { createPortal } from "react-dom";
import { AlertTriangle, Check } from "lucide-react";
import type { StationItem } from "../api";
import { BatchProgressPanel } from "../components/BatchProgressPanel";
import { RobotStopButton } from "../components/RobotControls";
import { bilingual } from "../i18n";
import { stationDetailsID } from "../lib/stationElementIDs";
import { CameraPreviewDialog } from "./CameraPreviewDialog";
import { StationDetailDialog } from "./StationDetailDialog";
import { StationDetailPanel } from "./StationDetailPanel";
import { keyOf } from "../lib/stationKeys";
import type { StationsPageModel } from "./useStationsPage";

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

type ToastProps<Name extends "power" | "restart"> = Pick<StationsPageModel["actions"], Name> & {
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

function StationDetail({ page, item }: { page: StationsPageModel; item: StationItem }) {
  const { actions, data, fleet, overlayState, zh } = page;
  const { actionError, admissionPending } = actions;
  const key = keyOf(item);
  const close = () => overlayState.closePanel(item);
  return (
    <StationDetailDialog labelledBy={`${stationDetailsID(item)}-title`} onClose={close}>
      <StationDetailPanel
        key={`panel-${key}`}
        station={item}
        cluster={page.clusterOf(item)}
        siteNode={data.siteNodeOf(item)}
        admission={page.admissionOf(item)}
        hasNode={key in data.nodesByKey}
        labels={fleet.labelsOf(item)}
        powerNote={fleet.powerNoteOf(key)}
        repairNote={data.nodesByKey[key]?.metadata.annotations?.["rlark.io/repair"]}
        siteDataState={data.siteDataStateOf(item)}
        refreshError={actionError?.key === key ? actionError.message : data.error}
        now={data.now}
        zh={zh}
        deleting={actions.deletePending === key}
        admissionPending={admissionPending?.key === key ? admissionPending.kind : ""}
        cameraActive={!overlayState.zoom}
        onPower={(action, label) => actions.powerPress(item, action, label)}
        onDismiss={close}
        onDelete={() => void actions.removeRecord(item)}
        onReissue={() => void actions.actAdmission(item, "reissue")}
        onRevoke={() => void actions.actAdmission(item, "revoke")}
        onRefresh={() => {
          actions.setActionError(undefined);
          void data.load();
        }}
        onZoom={(cameraView, trigger) => page.openZoom(item, cameraView, trigger)}
      />
    </StationDetailDialog>
  );
}

// The dialogs, the toasts and the page's stop. An open dialog covers the page, so what must stay in reach moves
// into the dialog's own hosts.
export function StationOverlays({ page }: { page: StationsPageModel }) {
  const { detailItem, overlayState, viewState, zh } = page;
  const { zoom, toastHost, stopHost } = overlayState;
  const { heldRobots } = page.fleet;
  const { power, restart } = page.actions;
  const { fps } = viewState;
  const inToastHost = (toast: ReactNode) => (toastHost ? createPortal(toast, toastHost) : toast);
  // The batch panel tells a batch's progress on the bare page; under a dialog the toast does.
  const batchPanelHidden = !power.batch || detailItem || zoom;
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
          onDismiss={overlayState.closeZoom}
        />
      )}
      {detailItem && <StationDetail page={page} item={detailItem} />}
      {heldRobots.length > 0 && (stopHost ? createPortal(stopAll, stopHost) : stopAll)}
      {!detailItem && !zoom && (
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
