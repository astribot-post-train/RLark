import { useState } from "react";
import { StationHardware } from "./StationHardware";
import { ChevronDown, Fingerprint } from "lucide-react";
import type { ClusterSummary } from "../../types";
import { isControlPlaneLabels } from "../../utils/nodeVisibility";
import type { StationItem } from "../api";
import { NodeLinks } from "../components/NodeLinks";
import { bilingual } from "../i18n";
import { cameraCells, publishedCameras, type CameraView } from "../lib/cameras";
import { nodeSelfLink } from "../lib/nodeNetwork";
import { stationHasNodeUIDConflict } from "../lib/nodeRemoval";
import { isRobotNode } from "../lib/robotPower.js";
import type { NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import { stationPhase, stationRecoveryHint } from "../lib/stationDisplay";
import { conditionView, stationDeleteReason } from "../lib/stationDrawer";
import { StationBodyStatePanel } from "./StationBodyStatePanel";
import {
  StationConflictBanner,
  StationDetailHeader,
  StationMetadataColumns,
  StationRobotSection,
  type StationPower,
} from "./StationDetailSections";
import { StationRunningImages } from "./StationRunningImages";

export type { StationPower };

// The open station inside StationDetailDialog: identity, network, admission, conditions, robot power and cameras.
export function StationDetailPanel({
  station,
  cluster,
  siteNode,
  admission,
  hasNode,
  labels,
  powerNote,
  repairNote,
  siteDataState,
  refreshError,
  now,
  zh,
  power,
  deleting,
  admissionPending,
  onDismiss,
  onDelete,
  onReissue,
  onRevoke,
  onRefresh,
  onZoom,
  cameraActive,
}: {
  station: StationItem;
  cluster?: ClusterSummary;
  siteNode?: SiteNode;
  admission?: NodeAdmission;
  hasNode: boolean;
  labels?: Record<string, string>;
  powerNote?: string;
  // The annotation rlark.io/repair: the robot's repair pipeline (repair.py).
  repairNote?: string;
  siteDataState: "loading" | "ready" | "unavailable";
  refreshError: string;
  now: number;
  zh: boolean;
  power: StationPower;
  deleting: boolean;
  admissionPending: "reissue" | "revoke" | "";
  onDismiss: () => void;
  onDelete: () => void;
  onReissue: () => void;
  onRevoke: () => void;
  onRefresh: () => void;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
  // False while the camera zoom dialog owns the picture: the wall pauses its loops and resumes on return.
  cameraActive: boolean;
}) {
  const t = bilingual(zh);
  const phase = stationPhase(station);
  const retired = phase === "Retired";
  const robot = isRobotNode(labels) && !retired;
  const controlPlane = isControlPlaneLabels(labels);
  const uidConflict = stationHasNodeUIDConflict(station);
  const canMonitor = robot && !uidConflict && !!station.spec.nodeUID;
  const [monitor, setMonitor] = useState(() =>
    new URLSearchParams(window.location.search).get("hardware") ===
      `${station.metadata.namespace}/${station.metadata.name}`,
  );
  const deleteReason = stationDeleteReason(station, hasNode, zh);
  const detailsID = `station-details-${station.metadata.namespace}-${station.metadata.name}`;
  const titleID = `${detailsID}-title`;
  const deleteReasonID = `${detailsID}-delete-reason`;

  const conditions = conditionView(station, now, zh);
  const cameraList = cameraCells(
    publishedCameras(siteNode?.cameras),
    zh,
    siteDataState !== "unavailable",
  );
  const bodyStateClusterID = cluster?.id ?? station.spec.clusterID;
  const cameraIssues = robot
    ? cameraList.filter(
        (cell) =>
          cell.present !== false &&
          (cell.tone === "failed" ||
            cell.tone === "pending" ||
            Boolean(cell.note) ||
            Boolean(cell.advice)),
      )
    : [];

  const reissueDisabled = !cluster || admissionPending === "reissue" || deleting;
  const revokeDisabled = !cluster || !admission || admissionPending === "revoke" || deleting;
  const deleteDisabled = Boolean(deleteReason) || deleting || Boolean(admissionPending);
  const unresolvedCluster = t("集群未确定。", "The cluster is unresolved.");
  const reissueReason = !cluster ? unresolvedCluster : "";
  const revokeReason = !cluster
    ? unresolvedCluster
    : !admission
      ? t("该节点没有入网记录。", "This node has no admission record.")
      : "";

  return (
    <section id={detailsID} className="station-detail-panel" data-monitoring={canMonitor && monitor} aria-labelledby={titleID}>
      <StationDetailHeader
        station={station}
        detailsID={detailsID}
        titleID={titleID}
        deleteReasonID={deleteReasonID}
        phase={phase}
        controlPlane={controlPlane}
        uidConflict={uidConflict}
        reissueDisabled={reissueDisabled}
        revokeDisabled={revokeDisabled}
        deleteDisabled={deleteDisabled}
        reissueReason={reissueReason}
        revokeReason={revokeReason}
        deleteReason={deleteReason}
        admissionPending={admissionPending}
        deleting={deleting}
        zh={zh}
        onRefresh={onRefresh}
        onReissue={onReissue}
        onRevoke={onRevoke}
        onDelete={onDelete}
        onDismiss={onDismiss}
      />

      {canMonitor && (
        <div className="host-tabs">
          <button type="button" aria-pressed={!monitor} onClick={() => setMonitor(false)}>{t("概览", "Overview")}</button>
          <button type="button" aria-pressed={monitor} onClick={() => setMonitor(true)}>{t("硬件监控", "Hardware")}</button>
        </div>
      )}
      {canMonitor && monitor ? (
        <StationHardware key={station.spec.nodeUID} station={station} zh={zh} />
      ) : <>
      {refreshError && (
        <div className="cert-error station-detail-alert" role="alert">
          <span>{refreshError}</span>
          <button type="button" className="secondary-button" onClick={onRefresh}>
            {t("重试", "Retry")}
          </button>
        </div>
      )}

      {!retired && phase !== "Bound" && (
        <p className="station-detail-recovery" role="note">
          {stationRecoveryHint(station, now, zh)}
        </p>
      )}

      {phase === "Conflict" && (
        <StationConflictBanner
          recordedUID={station.spec.nodeUID}
          conflictUID={station.status?.observation?.nodeUID}
          zh={zh}
        />
      )}

      {robot && (
        <StationRobotSection
          station={station}
          siteNode={siteNode}
          labels={labels}
          powerNote={powerNote}
          repairNote={repairNote}
          power={power}
          cameraActive={cameraActive}
          zh={zh}
          onZoom={onZoom}
        />
      )}

      {robot && bodyStateClusterID && station.spec.nodeUID && (
        <StationBodyStatePanel
          name={station.metadata.name}
          clusterID={bodyStateClusterID}
          uid={station.spec.nodeUID}
          zh={zh}
        />
      )}

      <details className="station-detail-metadata">
        <summary>
          <span>
            <Fingerprint size={15} aria-hidden="true" />
            {t("身份、网络与条件", "Identity, network and conditions")}
          </span>
          <ChevronDown size={16} aria-hidden="true" />
        </summary>
        <StationMetadataColumns
          station={station}
          cluster={cluster}
          siteNode={siteNode}
          admission={admission}
          siteDataState={siteDataState}
          cameraIssues={cameraIssues}
          conditions={conditions}
          zh={zh}
        />
        {siteNode && (
          <NodeLinks
            network={{
              site: {
                online: siteNode.online,
                links: siteNode.network?.links ?? [],
                summary: siteNode.network?.link_summary ?? "",
                self: nodeSelfLink(siteNode.link),
              },
            }}
            zh={zh}
            collapsible
          />
        )}
      </details>

      {!retired && (
        <StationRunningImages
          name={station.metadata.name}
          clusterID={cluster?.id ?? ""}
          uid={station.spec.nodeUID}
          zh={zh}
        />
      )}
      </>}
    </section>
  );
}
