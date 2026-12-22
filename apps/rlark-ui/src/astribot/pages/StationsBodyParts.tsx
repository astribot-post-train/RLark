import type { ComponentProps, ReactNode } from "react";
import { createPortal } from "react-dom";
import { ChevronDown, House } from "lucide-react";
import { RefreshOverlay } from "../../components/shared";
import type { ClusterSummary, CRDNode } from "../../types";
import { isControlPlaneLabels } from "../../utils/nodeVisibility";
import type { StationItem } from "../api";
import { BatchProgressPanel } from "../components/BatchProgressPanel";
import { homeCaution, RobotControls, RobotStopButton } from "../components/RobotControls";
import { RobotHolderBar } from "../components/RobotHolderSwitch";
import type { useNodeRestart } from "../components/useNodeRestart";
import type { useRobotPower } from "../components/useRobotPower";
import { bilingual } from "../i18n";
import type { CameraCell, CameraFps, CameraView } from "../lib/cameras";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import type { ControlledRobot } from "../lib/robotPower.js";
import type { IssuedNodeAdmission, NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import {
  stationCameraCells,
  type FleetStation,
  type FleetViewMode,
  type StationFleetMeta,
} from "../lib/stationFleet";
import type { FleetGroup } from "../lib/stationFleetView";
import { keyOf, selectionKey } from "../lib/stationKeys";
import { CameraPreviewDialog } from "./CameraPreviewDialog";
import { CameraWallView } from "./CameraWallView";
import type { StationCardVariant } from "./StationCard";
import { StationDetailDialog } from "./StationDetailDialog";
import { StationDetailPanel } from "./StationDetailPanel";
import { OperationToast } from "./StationListParts";
import { AdmissionRecords } from "./StationRecords";
import { CardGrid, StationGroup, StationGroupToggle } from "./StationsSharedView";
import { StationsTableView } from "./StationsTableView";

export function StationOverlays({
  overlay,
  data,
  actions,
}: {
  overlay: {
    zoom?: { item: StationItem; view: CameraView; cell?: CameraCell; trigger: HTMLElement };
    detailItem?: StationItem;
    detailsID: string;
    toastHost: HTMLElement | null;
    stopHost: HTMLElement | null;
    onDismissZoom: () => void;
    onClosePanel: (item: StationItem) => void;
    onOpenZoom: (item: StationItem, view: CameraView, trigger: HTMLElement) => void;
  };
  data: {
    clusters: ClusterSummary[];
    nodesByKey: Record<string, CRDNode>;
    siteDataStateOf: (item: StationItem) => "loading" | "ready" | "unavailable";
    loadError: string;
    heldRobots: ControlledRobot[];
    fps: CameraFps;
    now: number;
    zh: boolean;
    siteNodeOf: (item: StationItem) => SiteNode | undefined;
    admissionOf: (item: StationItem) => NodeAdmission | undefined;
    labelsOf: (item: StationItem) => Record<string, string> | undefined;
    powerNoteOf: (key: string) => string | undefined;
  };
  actions: {
    actionError?: { key: string; message: string };
    deletePending: string;
    admissionPending?: { key: string; kind: "reissue" | "revoke" };
    power: ReturnType<typeof useRobotPower>;
    restart: ReturnType<typeof useNodeRestart>;
    onPowerPress: ComponentProps<typeof StationsTableView>["onPower"];
    onDelete: (item: StationItem) => void;
    onReissue: (item: StationItem) => void;
    onRevoke: (item: StationItem) => void;
    onRefresh: () => void;
  };
}) {
  const { zoom, detailItem, detailsID, toastHost, stopHost, onDismissZoom, onClosePanel, onOpenZoom } = overlay;
  const { clusters, nodesByKey, siteDataStateOf, loadError, heldRobots, fps, now, zh, siteNodeOf, admissionOf, labelsOf, powerNoteOf } = data;
  const { actionError, deletePending, admissionPending, power, restart, onPowerPress, onDelete, onReissue, onRevoke, onRefresh } = actions;
  const t = bilingual(zh);
  const powerToast = (
    <OperationToast
      state={power}
      inDialog={Boolean(toastHost)}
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
  const restartToast = (
    <OperationToast
      state={restart}
      inDialog={Boolean(toastHost)}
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
          onDismiss={onDismissZoom}
        />
      )}
      {detailItem && (
        <StationDetailDialog
          labelledBy={`${detailsID}-title`}
          onClose={() => onClosePanel(detailItem)}
        >
          <StationDetailPanel
            key={`panel-${keyOf(detailItem)}`}
            station={detailItem}
            cluster={clusterForStation(clusters, detailItem.metadata.namespace)}
            siteNode={siteNodeOf(detailItem)}
            admission={admissionOf(detailItem)}
            hasNode={keyOf(detailItem) in nodesByKey}
            labels={labelsOf(detailItem)}
            powerNote={powerNoteOf(keyOf(detailItem))}
            repairNote={nodesByKey[keyOf(detailItem)]?.metadata.annotations?.["rlark.io/repair"]}
            siteDataState={siteDataStateOf(detailItem)}
            refreshError={actionError?.key === keyOf(detailItem) ? actionError.message : loadError}
            now={now}
            zh={zh}
            power={{ press: (action, label) => onPowerPress(detailItem, action, label) }}
            deleting={deletePending === keyOf(detailItem)}
            admissionPending={
              admissionPending?.key === keyOf(detailItem) ? admissionPending.kind : ""
            }
            onDismiss={() => onClosePanel(detailItem)}
            cameraActive={!zoom}
            onDelete={() => onDelete(detailItem)}
            onReissue={() => onReissue(detailItem)}
            onRevoke={() => onRevoke(detailItem)}
            onRefresh={onRefresh}
            onZoom={(cameraView, trigger) => onOpenZoom(detailItem, cameraView, trigger)}
          />
        </StationDetailDialog>
      )}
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
        (!power.batch || detailItem || zoom) &&
        (toastHost ? createPortal(powerToast, toastHost) : powerToast)}
      {(restart.pending || restart.message) &&
        (toastHost ? createPortal(restartToast, toastHost) : restartToast)}
    </>
  );
}

export function StationsSelectionBar({
  view,
  zh,
  fleet,
  power,
  toggles,
  selection,
  groups,
  groupProps,
}: {
  view: FleetViewMode;
  zh: boolean;
  fleet: {
    holderItems: FleetStation[];
    holderNode: (item: StationItem) => CRDNode;
    entries: ControlledRobot[];
    chosenEntries: ControlledRobot[];
    heldRobots: ControlledRobot[];
  };
  power: ReturnType<typeof useRobotPower>;
  toggles: {
    poseDesiredHome: boolean;
    poseDesiredPending: boolean;
    notHome: string[];
    callsMuted: boolean;
    muting: boolean;
    onToggleDesiredPose: () => void;
    onMuteCalls: () => void;
  };
  selection: {
    chosen: Set<string>;
    onChoose: (item: StationItem, checked: boolean) => void;
    onSelectVisible: () => void;
    onClearChosen: () => void;
    onAddToWall: () => void;
  };
  groups: Map<string, FleetGroup>;
  groupProps: (group: FleetGroup) => Parameters<typeof StationGroupToggle>[0];
}) {
  const { holderItems, holderNode, entries, chosenEntries, heldRobots } = fleet;
  const { poseDesiredHome, poseDesiredPending, notHome, callsMuted, muting, onToggleDesiredPose, onMuteCalls } = toggles;
  const { chosen, onChoose, onSelectVisible, onClearChosen, onAddToWall } = selection;
  const t = bilingual(zh);
  const poseTitle = t(
    `把选中的机器人设为期望回位：空闲且驱动在跑时自动回位，没到位会重试；外部控制或 Run 接手后退出，再按一次恢复（Run 占用中时打断它回位一次）。点亮时再点取消。${homeCaution(zh)}`,
    `Want the chosen robots home: each homes by itself whenever idle and ready, and tries again until there; external control or a Run takes it out, a press takes it back (interrupting a Run to home it once). Press again while lit to allow any pose. ${homeCaution(zh)}`,
  );
  const poseLabel = poseDesiredHome
    ? t(`期望回位中（${chosenEntries.length} 台）`, `Wanted home (${chosenEntries.length})`)
    : t(`期望回位（${chosenEntries.length} 台）`, `Want home (${chosenEntries.length})`);
  return (
    <>
      <div className="stations-selection">
        <RobotHolderBar
          nodes={holderItems.map(holderNode)}
          chosen={
            new Set(
              holderItems.filter((item) => chosen.has(selectionKey(item))).map(keyOf),
            )
          }
          zh={zh}
          onChoose={(keys, on) =>
            holderItems
              .filter((item) => keys.includes(keyOf(item)))
              .forEach((item) => onChoose(item, on))
          }
        />
        {entries.length > 0 && (
          <button
            type="button"
            className="secondary-button"
            disabled={chosenEntries.length === entries.length}
            onClick={onSelectVisible}
          >
            {t(`选中筛选出的 ${entries.length} 台`, `Select ${entries.length} matching`)}
          </button>
        )}
        {entries.length > 0 && (
          <>
            <button
              type="button"
              className="secondary-button"
              disabled={!chosen.size}
              onClick={onClearChosen}
            >
              {t("清空选择", "Clear selection")}
            </button>
            <button
              type="button"
              className="secondary-button"
              disabled={!chosenEntries.length}
              onClick={onAddToWall}
            >
              {t("加入监控墙", "Add to camera wall")}
            </button>
            <RobotControls
              robots={entries}
              chosen={chosenEntries}
              power={power}
              zh={zh}
              showMessage={false}
              showCount={entries.length !== holderItems.length}
              showStop={false}
              showHome={false}
            />
            <button
              type="button"
              className={poseDesiredHome ? "primary-button" : "secondary-button"}
              aria-pressed={poseDesiredHome}
              disabled={poseDesiredPending || !chosenEntries.length}
              title={poseTitle}
              onClick={onToggleDesiredPose}
            >
              <House size={14} />
              {poseLabel}
            </button>
            {notHome.length > 0 && (
              <small className="stations-not-home" role="status" title={notHome.join("\n")}>
                {t(`未回位 ${notHome.length} 台`, `${notHome.length} not home`)}
              </small>
            )}
          </>
        )}
        <button
          type="button"
          className={callsMuted ? "primary-button" : "secondary-button"}
          aria-pressed={callsMuted}
          disabled={muting || !heldRobots.length}
          title={t(
            "期望状态：点亮后所有机器人的呼叫只亮红灯不播报，再点一次恢复红灯+播报（无需选中）",
            "Desired mute: when lit, all robot calls show red lamp without voice; press again to restore voice (no selection needed)",
          )}
          onClick={onMuteCalls}
        >
          {callsMuted ? t("呼叫已静音", "Calls muted") : t("呼叫静音", "Mute calls")}
        </button>
      </div>
      {view === "table" && groups.size > 0 && (
        <div
          className="stations-table-clusters"
          role="group"
          aria-label={t("折叠集群", "Collapse clusters")}
        >
          {[...groups.values()].map((group) => (
            <StationGroupToggle key={group.id} {...groupProps(group)} />
          ))}
        </div>
      )}
    </>
  );
}

export function StationsAdmissionsSection({
  showAdmissions,
  admissionsLoading,
  recordAdmissions,
  clusters,
  admissionError,
  zh,
  onToggle,
  onJoin,
  onChanged,
}: {
  showAdmissions: boolean;
  admissionsLoading: boolean;
  recordAdmissions: NodeAdmission[];
  clusters: ClusterSummary[];
  admissionError: string;
  zh: boolean;
  onToggle: () => void;
  onJoin: (reissued?: IssuedNodeAdmission, sshJoin?: NodeJoinTarget) => void;
  onChanged: () => Promise<void>;
}) {
  const t = bilingual(zh);
  return (
    <section className="stations-admission-section" aria-labelledby="stations-admissions-title">
      <header className="stations-admission-section-heading">
        <button
          type="button"
          id="stations-admissions-title"
          className="stations-group-toggle"
          aria-expanded={showAdmissions}
          onClick={onToggle}
        >
          <ChevronDown size={14} aria-hidden="true" />
          <strong>{t("入网记录", "Admission records")}</strong>
        </button>
        {showAdmissions && (
          <span className="stations-table-count">
            {recordAdmissions.length} {t("条记录", "records")}
          </span>
        )}
      </header>
      {showAdmissions &&
        (admissionsLoading ? (
          <div className="stations-state muted">
            {t("正在加载入网记录…", "Loading admission records…")}
          </div>
        ) : (
          <AdmissionRecords
            admissions={recordAdmissions}
            clusters={clusters}
            loadError={admissionError}
            zh={zh}
            onJoin={onJoin}
            onChanged={onChanged}
          />
        ))}
    </section>
  );
}

export function StationsBodyContent({
  status,
  view,
  fleet,
  selection,
  actions,
  renderCard,
  renderRow,
}: {
  status: {
    loading: boolean;
    refreshing: boolean;
    itemsCount: number;
    now: number;
    zh: boolean;
  };
  view: {
    mode: FleetViewMode;
    fps: CameraFps;
    currentWallPage: number;
    collapsed: Set<string>;
    groupProps: (group: FleetGroup) => Parameters<typeof StationGroupToggle>[0];
  };
  fleet: {
    wallItems: FleetStation[];
    visible: FleetStation[];
    unfolded: FleetStation[];
    metaByKey: Map<string, StationFleetMeta>;
    nodesByKey: Record<string, CRDNode>;
    groups: Map<string, FleetGroup>;
    cardKeys: Set<string>;
    labelsOf: (item: StationItem) => Record<string, string> | undefined;
    isRobotItem: (item: StationItem) => boolean;
    isRobotPlace: (item: StationItem) => boolean;
    isHolderItem: (item: StationItem) => boolean;
    holderSwitch: (item: StationItem) => ReactNode;
  };
  selection: {
    chosen: Set<string>;
    onChoose: (item: StationItem, checked: boolean) => void;
  };
  actions: {
    recheckKey: string;
    restartBusy: (item: StationItem) => boolean;
    onPower: ComponentProps<typeof StationsTableView>["onPower"];
    onDetails: (item: StationItem) => void;
    onRecheck: (item: StationItem) => void;
    onRejoin: (item: StationItem) => void;
    onOpenZoom: (item: StationItem, view: CameraView, trigger: HTMLElement) => void;
  };
  renderCard: (item: StationItem, variant: StationCardVariant) => ReactNode;
  renderRow: (item: StationItem) => ReactNode;
}) {
  const { loading, refreshing, itemsCount, now, zh } = status;
  const { mode, fps, currentWallPage, collapsed, groupProps } = view;
  const {
    wallItems,
    visible,
    unfolded,
    metaByKey,
    nodesByKey,
    groups,
    cardKeys,
    labelsOf,
    isRobotItem,
    isRobotPlace,
    isHolderItem,
    holderSwitch,
  } = fleet;
  const { chosen, onChoose } = selection;
  const { recheckKey, restartBusy, onPower, onDetails, onRecheck, onRejoin, onOpenZoom } = actions;
  const t = bilingual(zh);
  let body: ReactNode;
  if (loading && itemsCount === 0) {
    body = <div className="stations-state muted">{t("正在加载…", "Loading…")}</div>;
  } else if (mode === "wall") {
    body = (
      <CameraWallView
        items={wallItems}
        metaByKey={metaByKey}
        zh={zh}
        fps={fps}
        page={currentWallPage}
        onPreview={onOpenZoom}
      />
    );
  } else if (visible.length === 0) {
    body = (
      <div className="stations-state muted">{t("没有匹配的场站节点", "No matching site nodes")}</div>
    );
  } else if (mode === "table") {
    const tableChosen = new Set(
      visible
        .filter((item) => (isRobotItem(item) || isHolderItem(item)) && chosen.has(selectionKey(item)))
        .map(keyOf),
    );
    body = (
      <StationsTableView
        items={unfolded}
        metaByKey={metaByKey}
        nodesByKey={nodesByKey}
        chosen={tableChosen}
        holder={holderSwitch}
        now={now}
        zh={zh}
        restartBusy={restartBusy}
        recheckKey={recheckKey}
        onChoose={onChoose}
        onPower={onPower}
        onDetails={onDetails}
        onRecheck={onRecheck}
        onRejoin={onRejoin}
        onPreview={(item, trigger) => {
          const cells = stationCameraCells(item, zh);
          const primary =
            cells.find((cell) => cell.frames && cell.present !== false) ??
            cells.find((cell) => cell.present !== false) ??
            cells[0];
          if (primary) onOpenZoom(item, primary.view, trigger);
        }}
      />
    );
  } else {
    body = [...groups.values()].map((group) => {
      const pageItems = group.items.filter((item) => cardKeys.has(keyOf(item)));
      const isCollapsed = collapsed.has(group.id);
      if (!isCollapsed && !pageItems.length) return null;
      const controls = pageItems.filter((item) => isControlPlaneLabels(labelsOf(item)));
      const robots = pageItems.filter(
        (item) => isRobotPlace(item) && !isControlPlaneLabels(labelsOf(item)),
      );
      const others = pageItems.filter(
        (item) => !isControlPlaneLabels(labelsOf(item)) && !isRobotPlace(item),
      );
      return (
        <StationGroup key={group.id} {...groupProps(group)}>
          {controls.map((item) => renderCard(item, "control"))}
          {robots.length > 0 && (
            <CardGrid
              items={robots}
              className="is-robot-grid"
              renderCard={(item) => renderCard(item, "robot")}
            />
          )}
          {others.length > 0 && <div className="stations-inv-list">{others.map(renderRow)}</div>}
        </StationGroup>
      );
    });
  }

  return (
    <section
      className={`stations-groups refreshable-region${refreshing ? " is-refreshing" : ""}`}
      aria-busy={refreshing}
      aria-label={t("场站节点", "Site nodes")}
    >
      {body}
      <RefreshOverlay visible={refreshing} label={t("刷新中", "Refreshing")} />
    </section>
  );
}
