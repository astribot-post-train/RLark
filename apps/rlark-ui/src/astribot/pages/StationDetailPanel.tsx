import { useState, type ComponentProps } from "react";
import { ChevronDown, Fingerprint } from "lucide-react";
import type { StationItem } from "../api";
import { NodeLinks } from "../components/NodeLinks";
import { bilingual } from "../i18n";
import type { CameraView } from "../lib/cameras";
import { nodeSelfLink } from "../lib/nodeNetwork";
import { stationHasNodeUIDConflict } from "../lib/nodeRemoval";
import { isRobotNode, type RobotPowerAction } from "../lib/robotPower.js";
import type { SiteNode } from "../lib/siteNodeDisplay";
import { stationPhase, stationRecoveryHint } from "../lib/stationDisplay";
import { stationDetailsID } from "../lib/stationElementIDs";
import { keyOf } from "../lib/stationKeys";
import { StationBodyStatePanel } from "./StationBodyStatePanel";
import {
  StationConflictBanner,
  StationDetailHeader,
  type StationRecordActionsProps,
} from "./StationDetailHeader";
import { StationHardware } from "./StationHardware";
import { StationMetadataColumns } from "./StationMetadataColumns";
import { StationRobotSection } from "./StationRobotSection";
import { StationRunningImages } from "./StationRunningImages";
import type { SiteDataState } from "./useSiteNodes";

interface StationOverviewProps
  extends Pick<
    StationRecordActionsProps,
    "station" | "cluster" | "admission" | "zh" | "onRefresh"
  > {
  siteNode?: SiteNode;
  labels?: Record<string, string>;
  powerNote?: string;
  repairNote?: string;
  siteDataState: SiteDataState;
  refreshError: string;
  now: number;
  cameraActive: boolean;
  onPower: (action: RobotPowerAction, label: string) => void;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
}

// What needs attention before anything else: a failed refresh, how to bring the station back, an identity conflict.
function StationNotices({
  station,
  refreshError,
  now,
  zh,
  onRefresh,
}: Pick<StationOverviewProps, "station" | "refreshError" | "now" | "zh" | "onRefresh">) {
  const t = bilingual(zh);
  const phase = stationPhase(station);
  return (
    <>
      {refreshError && (
        <div className="cert-error station-detail-alert" role="alert">
          <span>{refreshError}</span>
          <button type="button" className="secondary-button" onClick={onRefresh}>
            {t("重试", "Retry")}
          </button>
        </div>
      )}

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
function StationMetadata(props: ComponentProps<typeof StationMetadataColumns>) {
  const { siteNode, zh } = props;
  return (
    <details className="station-detail-metadata">
      <summary>
        <span>
          <Fingerprint size={15} aria-hidden="true" />
          {bilingual(zh)("身份、网络与条件", "Identity, network and conditions")}
        </span>
        <ChevronDown size={16} aria-hidden="true" />
      </summary>
      <StationMetadataColumns {...props} />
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

function StationOverview({
  station,
  cluster,
  siteNode,
  admission,
  labels,
  powerNote,
  repairNote,
  siteDataState,
  refreshError,
  now,
  zh,
  cameraActive,
  onPower,
  onRefresh,
  onZoom,
}: StationOverviewProps) {
  const retired = stationPhase(station) === "Retired";
  const robot = isRobotNode(labels) && !retired;
  const bodyStateClusterID = cluster?.id ?? station.spec.clusterID;
  return (
    <>
      <StationNotices
        station={station}
        refreshError={refreshError}
        now={now}
        zh={zh}
        onRefresh={onRefresh}
      />

      {robot && (
        <StationRobotSection
          station={station}
          siteNode={siteNode}
          labels={labels}
          powerNote={powerNote}
          repairNote={repairNote}
          cameraActive={cameraActive}
          zh={zh}
          onPower={onPower}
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

      <StationMetadata
        station={station}
        cluster={cluster}
        siteNode={siteNode}
        admission={admission}
        labels={labels}
        siteDataState={siteDataState}
        now={now}
        zh={zh}
      />

      {!retired && (
        <StationRunningImages
          name={station.metadata.name}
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
export function StationDetailPanel(props: StationOverviewProps & StationRecordActionsProps) {
  const { station, labels, zh } = props;
  const t = bilingual(zh);
  const [monitor, setMonitor] = useState(() => linkedToHardware(station));
  const detailsID = stationDetailsID(station);
  const canMonitor =
    isRobotNode(labels) &&
    stationPhase(station) !== "Retired" &&
    !stationHasNodeUIDConflict(station) &&
    Boolean(station.spec.nodeUID);
  const monitoring = canMonitor && monitor;
  return (
    <section
      id={detailsID}
      className="station-detail-panel"
      data-monitoring={monitoring}
      aria-labelledby={`${detailsID}-title`}
    >
      <StationDetailHeader {...props} />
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
        <StationOverview {...props} />
      )}
    </section>
  );
}
