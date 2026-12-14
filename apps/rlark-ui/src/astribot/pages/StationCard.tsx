import {
  memo,
  useCallback,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
} from "react";
import { Camera, ChevronDown, ExternalLink } from "lucide-react";
import { request } from "../../api";
import { stationsApi, type StationItem } from "../api";
import type { ClusterSummary, CRDNode } from "../../types";
import { NodeName, type NodeRef } from "../components/NodeName";
import { RobotPoseButton, RobotPoseStatus, RobotStopButton } from "../components/RobotControls";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { RobotRollCall } from "../components/RobotRollCall";
import type { Machine } from "../lib/machine.js";
import type { RobotPowerRequest } from "../components/useRobotPower";
import {
  cameraCells,
  guestSnapshotCells,
  publishedCameras,
  type CameraFps,
  type CameraMediaClient,
  type CameraView,
} from "../lib/cameras";
import { robotVersions } from "../lib/robotVersions";
import { readRejoinObservation, subscribeRejoinObservation } from "../lib/robotRejoinTask";
import { stationFacts } from "../lib/stationDrawer";
import {
  shortUID,
  stationNetworkState,
  stationPhase,
  stationPhaseLabel,
  stationRecoveryHint,
  stationStatusClass,
} from "../lib/stationDisplay";
import {
  outstandingRestartText,
  restartProgressText,
  type NodeRestartObservation,
  type NodeRestartOutstanding,
  type NodeRestartProgress,
} from "../lib/nodeRestart";
import { admissionStateClass, admissionStateLabel, machineModel, type NodeAdmission, type SiteNode } from "../lib/siteNodeDisplay";
import {
  type RobotPowerAction,
  robotSelfCheckState,
  robotSelfCheckLabel,
  robotSelfCheckFailures,
  robotRepairTag,
  robotRepair,
  robotPowerStateNote,
  robotPowerCodes,
  robotPowerState,
  robotPowerDesired,
  robotPowerActionWait,
  robotPowerActionTiming,
  robotPowerActionBlocked,
  robotMaintenanceState,
  robotMaintenanceLabel,
} from "../lib/robotPower.js";
import { desiredPoseView, robotPoseDesired } from "../lib/robotPose";
import { vendorPageURL } from "../lib/nodeNetwork";
import { vendorCodesLabel } from "../lib/vendorCodes";
import { headsetState, parseRobotVR } from "../lib/robotVR";
import { NetworkBadge } from "./StationFields";
import { CameraWall } from "./CameraWall";

// The card says a robot's state in two or three words; the open detail has the full wording.
const cardPowerDesired = (state: string, zh: boolean) =>
  state === "ready" ? (zh ? "运行" : "Run")
    : state === "powered" ? (zh ? "已上电" : "Powered")
      : state === "off" ? (zh ? "下电" : "Off")
        : state;
const cardPowerActual = (state: string | null, zh: boolean) =>
  state === "ready" ? (zh ? "运行中" : "Running")
    : state === "powered" ? (zh ? "已上电" : "Powered")
      : state === "off" ? (zh ? "未上电" : "Off")
        : state === "estop" ? (zh ? "急停" : "E-stop")
          : state === "fault" ? (zh ? "硬件报错" : "Hardware error")
            : state === "unknown" ? (zh ? "读不到" : "Unreadable")
              : "";

// What a just-sent power request reads on its card: the command on its way, then the Gateway's acceptance, then
// what the robot itself reports within the action's bounded window.
const powerRequestText = (request: RobotPowerRequest, zh: boolean): { text: string; title: string } => {
  const timing = request.action ? robotPowerActionTiming(request.action, zh) : "";
  const wait = request.action ? robotPowerActionWait(request.action, zh) : "";
  if (request.phase === "sending") {
    return { text: zh ? "请求中…" : "Sending…", title: zh ? "命令正在发送" : "The command is on its way" };
  }
  if (request.phase === "accepted") {
    return {
      text: [zh ? "已受理" : "Accepted", request.waiting || timing].filter(Boolean).join(" · "),
      title: [zh ? "Gateway 已受理，机器人还没上报到目标状态" : "Accepted by the Gateway; the robot has not reported the target state yet", wait, request.waiting && `${zh ? "电源服务" : "Power service"}: ${request.waiting}`].filter(Boolean).join(" · "),
    };
  }
  if (request.phase === "observed") {
    return { text: zh ? "已生效" : "Applied", title: zh ? "机器人已上报目标状态" : "The robot reports the target state" };
  }
  if (request.phase === "unconfirmed") {
    return {
      text: zh ? "已受理，未观测到" : "Accepted, not observed",
      title: [zh ? "限时内没有观测到目标状态" : "The target state was not observed in time", request.waiting ? `${zh ? "电源服务" : "Power service"}: ${request.waiting}` : (zh ? "原因见节点注解 rlark.io/power 的 waiting" : "See the Node annotation rlark.io/power (waiting)")].join(" · "),
    };
  }
  return { text: zh ? "失败" : "Failed", title: request.error || (zh ? "命令失败" : "The command failed") };
};

export type StationCardVariant = "robot" | "control";

// The recovery entry of a station the plane does not see as Bound: the page's normal load re-reads the node and the
// site network, and says where a browser-side check stops.
export interface StationRecheck {
  pending: boolean;
  run: () => void;
}

// The recovery line's Rejoin for a robot. A joined robot submits the station rejoin API; every other case only
// explains why it will not, and then offers the manual entry. The primary button never navigates.
export interface StationRejoinTask {
  phase: string;
  text: string;
  title: string;
  alert: boolean;
}

export interface StationRejoinControl {
  // Station key. Stage text for this key is subscribed here, so a poll does not re-render the page.
  liveKey: string;
  // The assessment shown when this robot must not be submitted automatically.
  notice?: string;
  // The button's tooltip.
  reason: string;
  // True while the submit is in flight or the NodeOperation is not terminal.
  pending: boolean;
  // The real task phase, when one is known for this cluster, node and operation.
  task?: StationRejoinTask;
  press: () => void;
  manual: () => void;
}

function readEmptyRejoin(): StationRejoinTask | undefined {
  return undefined;
}

// The administrator's whole-machine restart: a one-shot Node label the robot's tuner acts on once. The card shows the
// records it read from the Node and the progress the page is following, and leaves the tuner's own guards in charge.
export interface StationRestart {
  available: boolean;
  pending: boolean;
  blocked?: string;
  request?: NodeRestartProgress;
  outstanding?: NodeRestartOutstanding;
  observation?: NodeRestartObservation;
  start: () => void;
}

interface StationCardProps {
  station: StationItem;
  cluster?: ClusterSummary;
  node: NodeRef;
  siteNode?: SiteNode;
  cameraReport?: string;
  admission?: NodeAdmission;
  labels?: Record<string, string>;
  // The Node's annotation rlark.io/power.
  powerNote?: string;
  siteDataState: "loading" | "ready" | "unavailable";
  now: number;
  zh: boolean;
  expanded: boolean;
  chosen: boolean;
  power: { pending: boolean; press: (action: RobotPowerAction, label: string) => void; request?: RobotPowerRequest };
  restart?: StationRestart;
  recheck: StationRecheck;
  rejoin: StationRejoinControl;
  variant: StationCardVariant;
  liveEnabled: boolean;
  fps: CameraFps;
  onToggle: () => void;
  onChoose: (checked: boolean) => void;
  // The Machine of a robot that passes between its vendor and RLark.
  holderMachine?: Machine;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
  // "guest" is the robot operator's page: power, driver, hold-to-home and restart, plus JPEG snapshots of a
  // bound robot. None of the administrator's other controls (holder, vendor page, call, desired pose, rejoin).
  surface?: "admin" | "guest";
  guestActions?: ReactNode;
  chooseDisabled?: boolean;
  mediaClient?: CameraMediaClient;
  nodeUID?: string;
  // The guest page sets this when it may ask for pictures. The administrator's card always may.
  mediaActive?: boolean;
}

export const StationCard = memo(function StationCard({
  station, cluster, node, siteNode, admission, labels, powerNote, siteDataState, now, zh, expanded, chosen, power, restart, recheck, rejoin, variant, liveEnabled, fps,
  onToggle, onChoose, holderMachine, onZoom, cameraReport, surface = "admin", guestActions, chooseDisabled = false, mediaClient, nodeUID,
  mediaActive: guestMediaActive,
}: StationCardProps) {
  const admin = surface === "admin";
  const subscribeRejoin = useCallback((listener: () => void) => subscribeRejoinObservation(rejoin.liveKey, listener), [rejoin.liveKey]);
  const readRejoin = useCallback(() => readRejoinObservation(rejoin.liveKey), [rejoin.liveKey]);
  const observedRejoin = useSyncExternalStore(subscribeRejoin, readRejoin, readEmptyRejoin);
  const rejoinView = observedRejoin ?? rejoin.task;
  const phase = stationPhase(station);
  const retired = phase === "Retired";
  const robot = variant === "robot";
  const control = variant === "control";
  const facts = stationFacts(station, cluster, now, zh);
  const powerNow = robotPowerState(labels);
  const powerDesired = robotPowerDesired(labels);
  const selfCheck = robotSelfCheckState(labels);
  const maintenance = robotMaintenanceState(labels);
  const nodeAnnotations = (node?.metadata as { annotations?: Record<string, string> } | undefined)?.annotations;
  const repair = robotRepair(nodeAnnotations?.["rlark.io/repair"]);
  const selfCheckFailures = selfCheck === "failed" ? robotSelfCheckFailures(nodeAnnotations?.["rlark.io/self-check"]).join("、") : "";
  const repairTag = robotRepairTag(repair, zh);
  // The VR headset on the robot's Orin, if one is plugged in: a state to show, nothing waits on it.
  const headset = parseRobotVR(nodeAnnotations?.["rlark.io/vr"])?.headsets[0];
  const headsetView = headset && headsetState(headset, zh);
  const vendorPage = vendorPageURL({ ...node, metadata: { ...node.metadata, labels } } as CRDNode);
  // The tile always carries both power actions, both driver actions, home and its stop, grouped by function. What the
  // current state cannot act on stays visible but disabled, with the reason in its tooltip and on the note line; the
  // robot's power service still has the final say over any command that is sent.
  const actionGroups: { key: "power" | "driver"; label: string; actions: { action: RobotPowerAction; label: string }[] }[] = [
    { key: "power", label: zh ? "电源" : "Power", actions: [
      { action: "power_on", label: zh ? "上电" : "Power on" },
      { action: "power_off", label: zh ? "下电" : "Power off" },
    ] },
    { key: "driver", label: zh ? "驱动" : "Driver", actions: [
      { action: "driver_on", label: zh ? "启动驱动" : "Start driver" },
      { action: "driver_off", label: zh ? "关闭驱动" : "Stop driver" },
    ] },
  ];
  const held = labels?.["rlark.io/robot-holder"] === "vendor";
  // A robot RLark holds but the plane does not see: the power and camera states on its Node are its last report, so
  // the card says offline instead of repeating them as if they were live.
  const offline = !held && phase !== "Bound";
  // Why the robot is not what is wanted, by the vendor's codes: a fault's, or those a driver that falls at once fell on.
  const powerCodes = held ? "" : robotPowerCodes(nodeAnnotations?.["rlark.io/power"]);
  const codesNote = powerCodes && (powerNow === "fault" || (powerNow === "powered" && powerDesired === "ready"))
    ? `${powerNow === "fault" ? "" : zh ? "驱动起不来，" : "The driver does not stay up, "}${zh ? "厂商码" : "vendor codes"} ${vendorCodesLabel(powerCodes, zh)}` : "";
  // RLark is bound by no Run (user 12-08): its controls stay usable and interrupt the Run that holds the robot.
  const runNote = !held && labels?.["rlark.io/robot-claim"] ? (zh ? "Run 占用中，RLark 的上下电、驱动和回位会打断它" : "A Run holds the robot; RLark's power, driver and home controls interrupt it") : "";
  const stateNote = [held ? "" : robotPowerStateNote(powerNow, zh), runNote, codesNote].filter(Boolean).join(zh ? "；" : "; ");
  const requestView = power.request ? powerRequestText(power.request, zh) : undefined;
  const detailsID = `station-details-${station.metadata.namespace}-${station.metadata.name}`;
  const nameID = `${detailsID}-card-name`;
  const expanderID = `station-expand-${station.metadata.namespace}-${station.metadata.name}`;
  const published = publishedCameras(siteNode?.cameras ?? cameraReport);
  const fetchPictures = admin || guestMediaActive === true;
  const cameraList = !robot
    ? []
    : admin
      ? cameraCells(published, zh, siteDataState !== "unavailable").map((cell) => offline && cell.present !== false ? { ...cell, badge: zh ? "离线" : "Offline", tone: "stopped" as const, age: "—", frames: false, note: undefined, advice: undefined } : cell)
      : guestSnapshotCells(
          published,
          zh,
          fetchPictures && phase === "Bound" && !held,
        );
  const versions = robotVersions(nodeAnnotations, published, zh);
  // The measured rate is painted straight into this node by the stream effect, like the frame-age line.
  const measuredFps = useRef<HTMLSpanElement>(null);
  const online = phase === "Bound" && !held;
  // A robot that is away keeps its place: its tile stands as it does with a picture, saying why there is none.
  const placeholder = held ? (zh ? "归厂商使用" : "Held by its vendor") : online ? undefined : (zh ? "离线" : "Offline");
  // Only a station the plane does not see as Bound gets the recovery line; the facts above it already carry the last
  // report, and the tags carry the tunnel's state.
  const recoveryHint = !online && !retired && !held ? stationRecoveryHint(station, now, zh) : "";
  // A request this page follows wins over an older outstanding one; otherwise the Node's own record is shown so an
  // untracked request is visible to everyone who opens the tile.
  const restartView = restart?.request
    ? restartProgressText(restart.request, zh, restart.observation, now)
    : restart?.outstanding
      ? outstandingRestartText(restart.outstanding, zh)
      : undefined;
  const restartActive = Boolean(restart?.request && restart.request.phase !== "done" && restart.request.phase !== "failed");
  const restartBlocked = restart?.blocked
    || (restartActive ? (zh ? "这次重启还没有结束，等它结束或失败后再提交新的请求" : "This restart has not finished; wait for it to end or fail before asking again") : "");
  const restartPhase = restart?.request?.phase ?? restart?.outstanding?.phase ?? "submitted";
  const restartAlert = restart?.request?.phase === "failed";

  // Manual locate call (rlark.io/robot-call) is orthogonal to desired call mute (rlark.io/robot-call-mute).
  const [callOverride, setCallOverride] = useState<string>();
  const [callPending, setCallPending] = useState(false);
  const [commandReceipt, setCommandReceipt] = useState("");
  const [commandFailed, setCommandFailed] = useState(false);
  const nodeCall = (node?.metadata as { annotations?: Record<string, string> } | undefined)?.annotations?.["rlark.io/robot-call"] ?? "";
  // Ending a repair call writes "true" and then removes it, so the annotation may look unchanged; the repair phase
  // moving on also ends the override, or a later repair call would never show.
  useEffect(() => { setCallOverride(undefined); }, [nodeCall, repair?.phase]);
  const call = callOverride ?? nodeCall;
  // The robot also calls by itself once its repair pipeline gave up; ending the call at RLark (on, then off, which the
  // power service reads as acknowledged) quiets it.
  const repairCalling = repair?.phase === "called";
  const calling = call === "true" || (callOverride === undefined && repairCalling);
  const setCall = async (nextActive: boolean) => {
    setCallPending(true);
    setCommandReceipt("");
    setCommandFailed(false);
    try {
      if (!nextActive && repairCalling && nodeCall !== "true") {
        await stationsApi.setRobotCall(station.metadata.name, station.metadata.namespace, true);
      }
      await stationsApi.setRobotCall(station.metadata.name, station.metadata.namespace, nextActive);
      setCallOverride(nextActive ? "true" : "");
      setCommandReceipt(nextActive ? (zh ? "呼叫已发出" : "Locate call sent") : (zh ? "呼叫已停止" : "Locate call stopped"));
    } catch (reason) {
      setCallOverride(undefined);
      setCommandFailed(true);
      setCommandReceipt((reason as Error).message || (zh ? "呼叫失败" : "Locate call failed"));
    } finally {
      setCallPending(false);
    }
  };
  const toggleCall = () => setCall(!calling);

  // Desired pose (rlark.io/robot-pose=home.<when>) and where the robot is (rlark.io/pose-state, and why not home).
  const [poseDesiredOverride, setPoseDesiredOverride] = useState<string>();
  const [poseDesiredPending, setPoseDesiredPending] = useState(false);
  const nodePoseDesired = robotPoseDesired(labels);
  const desiredPose = desiredPoseView(labels, nodeAnnotations?.["rlark.io/power"], zh);
  useEffect(() => { setPoseDesiredOverride(undefined); }, [nodePoseDesired]);
  const poseDesired = poseDesiredOverride ?? nodePoseDesired;
  const toggleDesiredPose = async () => {
    const next: "" | "home" = poseDesired === "home" ? "" : "home";
    setPoseDesiredPending(true);
    setCommandReceipt("");
    setCommandFailed(false);
    try {
      await stationsApi.setRobotPose(station.metadata.name, station.metadata.namespace, next);
      setPoseDesiredOverride(next);
      setCommandReceipt(next === "home" ? (zh ? "期望回位已保存" : "Desired home saved") : (zh ? "已取消期望回位" : "Desired home cleared"));
    } catch (reason) {
      setPoseDesiredOverride(undefined);
      setCommandFailed(true);
      setCommandReceipt((reason as Error).message || (zh ? "期望姿态保存失败" : "Desired pose was not saved"));
    } finally {
      setPoseDesiredPending(false);
    }
  };

  const onKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    if (event.key !== "Escape" || !expanded) return;
    event.preventDefault();
    onToggle();
  };

  const expander = <button id={expanderID} type="button" className="secondary-button station-expand" aria-expanded={expanded} aria-controls={detailsID} onClick={onToggle}>
    {expanded ? (zh ? "收起详情" : "Collapse details") : (zh ? "展开详情" : "Expand details")}
    <ChevronDown size={14} className={expanded ? "is-open" : ""} aria-hidden="true" />
  </button>;

  if (control) {
    return <article className={`station-control-row${expanded ? " is-expanded" : ""}`} aria-labelledby={nameID} onKeyDown={onKeyDown}>
      <div className="station-control-name">
        <h3 id={nameID}><NodeName node={node} /></h3>
        <small>{zh ? "控制面" : "Control plane"} · UID {shortUID(station.spec.nodeUID)}</small>
      </div>
      <span className={`status ${stationStatusClass(phase)}`}><i />{stationPhaseLabel(phase, zh)}</span>
      {expander}
    </article>;
  }

  // The camera-wall tile: identity and controls live on the picture itself. An alert state (a power fault or
  // e-stop, a failed self-check, or maintenance) rings the tile so a problem reads from across the room. An offline
  // robot's self-check and versions are its last report: they stay readable but grey and raise no alert.
  const tileAlert = (!offline && (powerNow === "fault" || powerNow === "estop" || selfCheck === "failed")) || Boolean(maintenance);
  const lastReport = offline ? " is-muted" : "";
  const overlayTop = (cameraMetrics: RefObject<HTMLSpanElement | null>, cameraVersion?: string) => <>
    <div className="station-tile-overlay is-top">
      <div className="station-tile-top">
        <input type="checkbox" className="station-card-check" aria-label={zh ? `选中 ${station.metadata.name}` : `Select ${station.metadata.name}`} checked={chosen} disabled={chooseDisabled} onChange={(event) => onChoose(event.target.checked)} />
        <div className="station-tile-name">
          <div className="station-tile-title">
            <h3 id={nameID}><NodeName node={node} /></h3>
            <small ref={cameraMetrics} className="station-tile-camera-metrics" title={zh ? "主相机名称、帧龄与取图耗时。帧龄取自相机服务上报或采集时间戳对时，取图耗时由浏览器测量。" : "Main camera name, frame age and fetch time. Frame age comes from the camera service or its capture stamp; fetch time is measured in the browser."} />
            {cameraVersion && <small className="station-tile-camera-metrics">{cameraVersion}</small>}
          </div>
          <small>{machineModel(labels) || siteNode?.declared_type || siteNode?.observed_type || "—"} · <code className="inline-code">UID {shortUID(station.spec.nodeUID)}</code>{siteNode?.clock && <> · <span className={`station-tile-rtt${siteNode.clock.round_trip_ms > 10 ? " is-slow" : ""}`} title={zh ? "管理机经隧道到这台机器人的往返耗时（对时测量，约 30 s 一次）。超过 10 ms 说明链路排队，时钟只测得准到它的一半。" : "Round trip from the management plane to this robot through its tunnel (the clock measurement, about every 30 s). Over 10 ms the link is queued, and the clock is known only to half of it."}>{zh ? "往返" : "RTT"} {siteNode.clock.round_trip_ms < 10 ? siteNode.clock.round_trip_ms.toFixed(1) : Math.round(siteNode.clock.round_trip_ms)} ms</span></>}</small>
          {admin && <RobotHolderSwitch node={{ ...node, metadata: { ...node.metadata, namespace: station.metadata.namespace, labels } } as CRDNode} machine={holderMachine} zh={zh} />}
        </div>
        <small ref={measuredFps} className="station-tile-measured-fps" />
        <span className={`station-tile-phase status ${stationStatusClass(phase)}`}><i />{stationPhaseLabel(phase, zh)}</span>
        <button id={expanderID} type="button" className="station-tile-expand" aria-expanded={expanded} aria-haspopup="dialog" aria-controls={detailsID} aria-label={expanded ? (zh ? "收起详情" : "Collapse details") : (zh ? "展开详情" : "Expand details")} title={expanded ? (zh ? "收起详情" : "Collapse details") : (zh ? "展开详情" : "Expand details")} onClick={onToggle}>
          <span className="station-tile-expand-label">{expanded ? (zh ? "收起" : "Hide") : (zh ? "详情" : "Details")}</span>
          <ChevronDown size={13} className={expanded ? "is-open" : ""} aria-hidden="true" />
        </button>
      </div>
      <div className="station-tile-tags">
        {admission ? <span className={`station-tile-tag is-${admissionStateClass(admission.state)}`} title={admission.reason}>{admissionStateLabel(admission.state, zh)}</span> : null}
        {selfCheck && <span className={`station-tile-tag is-${offline ? "muted" : selfCheck === "failed" ? "alert" : selfCheck === "pending" ? "warning" : "good"}`} title={selfCheckFailures || undefined}>{zh ? "自检" : "Self-check "}{robotSelfCheckLabel(selfCheck, zh)}{selfCheckFailures && `${zh ? "：" : ": "}${selfCheckFailures}`}</span>}
        {maintenance && <span className="station-tile-tag is-warning" title={robotMaintenanceLabel(maintenance, zh)}>{zh ? "维护中" : "Maintenance"}</span>}
        {repairTag && <span className={`station-tile-tag is-${repairTag.tone}`} title={repairTag.title}>{repairTag.text}</span>}
        {siteNode?.identity_verified === "False" && <span className="station-tile-tag is-alert" title={siteNode?.identity_reason}>{zh ? "身份不匹配" : "identity mismatch"}</span>}
        <NetworkBadge state={stationNetworkState(station)} zh={zh} />
        {(versions.driver || versions.cameraDriver) && <span className={`station-tile-tag${lastReport}`} title={zh ? "厂商在机器人上的记录：x86 的整机驱动（发布标签和提交）、Orin 的相机驱动（提交）" : "The vendor's records on the robot: the robot's driver on the x86 (release tag and commit), the cameras' driver on the Orin (commit)"}>
          {[versions.driver && `${zh ? "整机驱动" : "Driver"} ${versions.driver}`, versions.cameraDriver && `${zh ? "相机驱动" : "Camera driver"} ${versions.cameraDriver}`].filter(Boolean).join(" · ")}
        </span>}
        {versions.images && <span className={`station-tile-tag${lastReport}`} title={zh ? "这台机器人的 Pod 在跑的镜像（摘要前 8 位）：RLark 的 s1u-robot 和应用的设备层" : "The images this robot's Pod runs (first 8 digest digits): RLark's s1u-robot and the application's device layer"}>{versions.images}</span>}
        {admin && vendorPage && <a className="station-tile-tag station-tile-vendor" href={vendorPage} target="_blank" rel="noreferrer">{zh ? "厂商页面" : "Vendor page"}<ExternalLink size={11} aria-hidden="true" /></a>}
      </div>
    </div>
  </>;
  // The state and hardware controls sit in a dock under the picture rather than on it, so nothing covers the
  // camera: a quiet status line (desired, then the robot's own actual state, then the request or restart chip)
  // above the functional control groups.
  const powerTone = offline ? "offline"
    : powerNow === "fault" || powerNow === "estop" ? "alert"
    : powerNow === "ready" ? "ready"
      : powerNow === "powered" ? "powered"
        : powerNow === "off" ? "off"
          : powerNow === "unknown" ? "unknown" : "none";
  const poseRobot = { key: `${station.metadata.namespace}/${station.metadata.name}`, node: station.metadata.name, namespace: station.metadata.namespace, labels: placeholder ? {} : labels, powerNote };
  const dock = <footer className="station-tile-dock">
    <div className="station-tile-dock-status" role="group" aria-label={zh ? "运行状态" : "Run state"}>
      <span className="station-tile-pill is-desired">
        <small>{zh ? "期望" : "Desired"}</small>
        <strong>{cardPowerDesired(powerDesired, zh)}</strong>
      </span>
      <span className={`station-tile-pill is-actual is-${powerTone}`}>
        <small>{zh ? "实际" : "Actual"}</small>
        {offline
          ? <strong className="is-muted">{zh ? "离线" : "Offline"}</strong>
          : powerNow
          ? <strong className={powerNow === "off" || powerNow === "unknown" ? "is-muted" : ""}>{cardPowerActual(powerNow, zh)}</strong>
          : <strong className="is-muted">{zh ? "未上报" : "No report"}</strong>}
      </span>
      {headset && headsetView && <span className={`station-tile-pill is-vr is-${headsetView.tone}`} title={`${headset.name} ${headset.serial}`}>
        <small>VR</small><strong>{headset.name || headset.serial}</strong><span>{headsetView.text}</span>
      </span>}
      {admin && !held && <RobotPoseStatus robot={poseRobot} zh={zh} />}
      {desiredPose && !desiredPose.home && <small className="station-tile-desired-pose" role="status" title={desiredPose.text}>{desiredPose.text}</small>}
      {admin && <button type="button" className={`station-tile-action is-call${calling ? " is-active" : ""}`} aria-pressed={calling} disabled={callPending || !online}
        title={calling ? (zh ? "停止呼叫定位，恢复正常灯色" : "Stop locate call") : (zh ? "呼叫机器人：亮红灯并每 10 秒播报本机编号" : "Locate robot: red lamp and voice alert every 10 s")}
        onClick={toggleCall}>{calling ? (zh ? "呼叫中" : "Calling") : (zh ? "呼叫" : "Call")}</button>}
      {rejoinView && <small className={`station-tile-rejoin-status is-${rejoinView.phase}`} role={rejoinView.alert ? "alert" : "status"} title={rejoinView.title}>{rejoinView.text}</small>}
      {restartView && <small className={`station-tile-restart is-${restartPhase}`} role={restartAlert ? "alert" : "status"} title={restartView.title}>{restartView.text}</small>}
      {requestView && <small className={`station-tile-request is-${power.request?.phase}`} role={power.request?.phase === "failed" ? "alert" : "status"} title={requestView.title}>{requestView.text}</small>}
      {commandReceipt && <small className={`station-tile-request${commandFailed ? " is-failed" : ""}`} role={commandFailed ? "alert" : "status"}>{commandReceipt}</small>}
    </div>
    <div className="station-tile-actions">
      {actionGroups.map((group) => <div key={group.key} className={`station-tile-action-group is-${group.key}`} role="group" aria-label={group.label}>
        {group.actions.map(({ action, label }) => {
          const blocked = placeholder ?? robotPowerActionBlocked(action, powerNow, zh);
          return <button key={action} type="button" className="station-tile-action" disabled={restart?.pending || restartActive || Boolean(blocked)}
            title={blocked || robotPowerActionWait(action, zh)} onClick={() => power.press(action, label)}>{label}</button>;
        })}
      </div>)}
      {admin && <div className="station-tile-action-group is-pose" role="group" aria-label={zh ? "回位" : "Home"}>
        <button type="button" className={`station-tile-action${poseDesired === "home" ? " is-active" : ""}`} aria-pressed={poseDesired === "home"} disabled={poseDesiredPending || held || !online}
          title={poseDesired === "home" ? `${desiredPose?.text ?? ""}${zh ? "。点击取消期望回位（允许任意姿势）" : ". Click to allow any pose"}` : (zh ? "点击设为期望回位：RLark 检测到未回位时自动回位" : "Set desired pose to HOME: RLark automatically homes when idle and away")}
          onClick={() => void toggleDesiredPose()}>
          {poseDesired === "home" ? (desiredPose?.short ?? (zh ? "期望回位" : "Want home")) : (zh ? "期望回位" : "Want home")}
        </button>
        <RobotPoseButton robots={[poseRobot]} zh={zh} />
        <RobotStopButton robots={[poseRobot]} zh={zh} disabled={held} />
          <RobotRollCall key={station.spec.nodeUID} node={poseRobot.node} namespace={poseRobot.namespace}
            uid={station.spec.nodeUID} number={labels?.["rlark.io/robot-id"]} powerNote={powerNote} zh={zh}
            blocked={placeholder || restartBlocked || (powerNow !== "ready" ? (zh ? "驱动未就绪" : "Driver not ready") : "")} />
      </div>}
      {guestActions}
      {admin && restart?.available && <div className={`station-tile-action-group is-restart${restartBlocked ? " is-blocked" : ""}`} role="group" aria-label={zh ? "整机" : "Machine"}>
        <button type="button" className="station-tile-action is-restart" disabled={power.pending || restart.pending || Boolean(restartBlocked)}
          title={restartBlocked || (zh ? "写入一次性 Node 标签 rlark.io/restart-request：robot tuner 按节点配置、占用与急停条件执行一次（节点只差 kubelet 重启时只重启 kubelet），结果写进 rlark.io/restart-request-state" : "Writes the one-shot Node label rlark.io/restart-request: the robot tuner runs it once under its node-profile, occupancy and emergency-stop guards (only kubelet when that is all the node profile needs) and records the outcome in rlark.io/restart-request-state")}
          onClick={restart.start}>{restart.pending ? (zh ? "提交中…" : "Requesting…") : (zh ? "整机重启" : "Restart")}</button>
      </div>}
      {stateNote && <small className="station-tile-action-note">{stateNote}</small>}
    </div>
  </footer>;
  return <article className={`station-tile${expanded ? " is-expanded" : ""}${chosen ? " is-selected" : ""}${retired ? " is-retired" : ""}${tileAlert ? " is-alert" : ""}`} aria-labelledby={nameID} onKeyDown={onKeyDown}>
    <CameraWall cells={cameraList} node={station.metadata.name} namespace={station.metadata.namespace} zh={zh} online={online || cameraList.some((cell) => cell.frames || cell.present !== false)} expanded={expanded} liveEnabled={liveEnabled} fps={fps} measuredFps={measuredFps} onZoom={onZoom} versions={versions.cameras}
      allowWhep={admin} mediaClient={mediaClient} nodeUID={nodeUID}
      mediaActive={fetchPictures}
      overlayTop={overlayTop} placeholder={placeholder} />
    {dock}
    <dl className="station-tile-facts">{facts.slice(0, 3).map((fact) => <div key={fact.key}><dt>{fact.label}</dt><dd>{fact.value}</dd></div>)}</dl>
    {admin && (recoveryHint || rejoin.notice || rejoinView) && <div className={`station-tile-recovery${rejoin.notice && !rejoinView ? " is-unavailable" : ""}${rejoinView?.alert ? " is-failed" : ""}`} role="note">
      <small className="station-tile-recovery-note" role={rejoinView?.alert ? "alert" : undefined} aria-live="polite" title={rejoinView?.title}>{rejoinView?.text || rejoin.notice || recoveryHint}</small>
      {recoveryHint && <div className="station-tile-recovery-actions">
        <button type="button" className="station-tile-recheck" disabled={recheck.pending} onClick={recheck.run}>{recheck.pending ? (zh ? "检测中…" : "Checking…") : (zh ? "重新检测" : "Re-check")}</button>
        <button type="button" className="station-tile-recheck station-tile-rejoin" disabled={recheck.pending || rejoin.pending}
          title={rejoin.reason} onClick={rejoin.press}>{rejoin.pending ? (zh ? "接入中…" : "Rejoining…") : (zh ? "重新接入" : "Rejoin")}</button>
        {(rejoin.notice || rejoin.task?.alert) && <button type="button" className="station-tile-recheck station-tile-rejoin-manual" onClick={rejoin.manual}>{zh ? "手动重新接入" : "Manual rejoin"}</button>}
      </div>}
    </div>}
  </article>;
}, (previous, next) => {
  const { power: beforePower, restart: beforeRestart, recheck: beforeRecheck, ...beforeCard } = previous;
  const { power: afterPower, restart: afterRestart, recheck: afterRecheck, ...afterCard } = next;
  return Object.keys(beforeCard).every((key) => {
    const field = key as keyof typeof beforeCard;
    return Object.is(beforeCard[field], afterCard[field]);
  }) && beforePower.pending === afterPower.pending && beforePower.request === afterPower.request
    && beforePower.press === afterPower.press && beforeRecheck.pending === afterRecheck.pending && beforeRecheck.run === afterRecheck.run
    && beforeRestart?.start === afterRestart?.start && beforeRestart?.available === afterRestart?.available
    && beforeRestart?.pending === afterRestart?.pending && beforeRestart?.blocked === afterRestart?.blocked
    && beforeRestart?.request === afterRestart?.request
    && JSON.stringify(beforeRestart?.outstanding) === JSON.stringify(afterRestart?.outstanding)
    && JSON.stringify(beforeRestart?.observation) === JSON.stringify(afterRestart?.observation);
});
