import { useState } from "react";
import { ChevronDown, Fingerprint } from "lucide-react";
import type { StationItem } from "../api";
import { ErrorNotice } from "../components/ErrorNotice";
import { NodeLinks } from "../components/NodeLinks";
import { bilingual } from "../i18n";
import { nodeSelfLink } from "../lib/nodeSelfLink";
import { stationHasNodeUIDConflict } from "../lib/stationRecord";
import { isRobotNode, type RobotPowerAction } from "../lib/robotPower.js";
import { stationPhase, stationRecoveryHint } from "../lib/stationDisplay";
import { stationDetailsID } from "../lib/stationElementIDs";
import { keyOf } from "../lib/stationKeys";
import { StationBodyStatePanel } from "./StationBodyStatePanel";
import {
  StationConflictBanner,
  StationDetailHeader,
  type StationDetailHeaderProps,
} from "./StationDetailHeader";
import { RobotCalibrationPanel } from "./RobotCalibrationPanel";
import { RobotPlaceEditor } from "./RobotPlaceEditor";
import { StationHardware } from "./StationHardware";
import { StationMetadataColumns } from "./StationMetadataColumns";
import { StationRobotSection } from "./StationRobotSection";
import { StationRunningImages } from "./StationRunningImages";
import type { StationView } from "./stationView";

interface StationOverviewProps {
  view: StationView;
  // Why the last read or action of the station failed.
  refreshError: string;
  // False while the camera zoom dialog owns the picture: the wall pauses its loops and resumes on return.
  cameraActive: boolean;
  onPower: (action: RobotPowerAction, label: string) => void;
  onRefresh: () => void;
}

// What needs attention before anything else: a failed refresh, how to bring the station back, an identity conflict.
function StationNotices({
  view: { item: station, now, zh },
  refreshError,
  onRefresh,
}: Pick<StationOverviewProps, "view" | "refreshError" | "onRefresh">) {
  const t = bilingual(zh);
  const phase = stationPhase(station);
  return (
    <>
      <ErrorNotice
        message={refreshError}
        className="station-detail-alert"
        retry={{ label: t("重试", "Retry"), onRetry: onRefresh }}
      />

      {phase !== "Retired" && phase !== "Bound" && (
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
    </>
  );
}

// Closed until asked for: who the machine is, how it joined and what its hubs see of it.
function StationMetadata({ view }: { view: StationView }) {
  const { siteNode, zh } = view;
  return (
    <details className="station-detail-metadata">
      <summary>
        <span>
          <Fingerprint size={15} aria-hidden="true" />
          {bilingual(zh)("身份、网络与条件", "Identity, network and conditions")}
        </span>
        <ChevronDown size={16} aria-hidden="true" />
      </summary>
      <StationMetadataColumns view={view} />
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
  );
}

function StationOverview({ view, refreshError, cameraActive, onPower, onRefresh }: StationOverviewProps) {
  const { item: station, cluster, labels, zh } = view;
  const { name } = station.metadata;
  const retired = stationPhase(station) === "Retired";
  const robot = isRobotNode(labels) && !retired;
  const bodyStateClusterID = cluster?.id ?? station.spec.clusterID;
  return (
    <>
      <StationNotices view={view} refreshError={refreshError} onRefresh={onRefresh} />
      {robot && <RobotPlaceEditor view={view} onSaved={onRefresh} />}
      {robot && <RobotCalibrationPanel view={view} onSaved={onRefresh} />}
      {robot && <StationRobotSection view={view} cameraActive={cameraActive} onPower={onPower} />}
      {robot && bodyStateClusterID && (
        <StationBodyStatePanel
          name={name}
          clusterID={bodyStateClusterID}
          uid={station.spec.nodeUID}
          zh={zh}
        />
      )}
      <StationMetadata view={view} />
      {!retired && (
        <StationRunningImages
          name={name}
          clusterID={cluster?.id ?? ""}
          uid={station.spec.nodeUID}
          zh={zh}
        />
      )}
    </>
  );
}

// A link with ?hardware=<namespace>/<name> opens that station on its hardware tab.
function linkedToHardware(item: StationItem) {
  return new URLSearchParams(window.location.search).get("hardware") === keyOf(item);
}

// The open station inside StationDetailDialog: identity, network, admission, conditions, robot power and cameras.
export function StationDetailPanel({
  record,
  onDismiss,
  ...overview
}: StationOverviewProps & Pick<StationDetailHeaderProps, "record" | "onDismiss">) {
  const { view, onRefresh } = overview;
  const { item: station, labels, zh } = view;
  const t = bilingual(zh);
  const [monitor, setMonitor] = useState(() => linkedToHardware(station));
  const detailsID = stationDetailsID(station);
  const canMonitor =
    isRobotNode(labels) &&
    stationPhase(station) !== "Retired" &&
    !stationHasNodeUIDConflict(station);
  const monitoring = canMonitor && monitor;
  return (
    <section
      id={detailsID}
      className="station-detail-panel"
      data-monitoring={monitoring}
      aria-labelledby={`${detailsID}-title`}
    >
      <StationDetailHeader view={view} record={record} onRefresh={onRefresh} onDismiss={onDismiss} />
      {canMonitor && (
        <div className="host-tabs">
          <button type="button" aria-pressed={!monitor} onClick={() => setMonitor(false)}>
            {t("概览", "Overview")}
          </button>
          <button type="button" aria-pressed={monitor} onClick={() => setMonitor(true)}>
            {t("硬件监控", "Hardware")}
          </button>
        </div>
      )}
      {monitoring ? (
        <StationHardware key={station.spec.nodeUID} station={station} zh={zh} />
      ) : (
        <StationOverview {...overview} />
      )}
    </section>
  );
}
