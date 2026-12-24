import type { KeyboardEvent } from "react";
import type { ClusterSummary, CRDNode } from "../../types";
import type { StationItem } from "../api";
import type { NodeRef } from "../components/NodeName";
import type { useRobotCommands } from "../components/useRobotCommands";
import type { RobotPowerRequest } from "../components/useRobotPower";
import type { CameraFps } from "../lib/cameraRequests";
import type { CameraView } from "../lib/cameras";
import type { ControlledRobot } from "../lib/controlledRobot";
import type { Machine } from "../lib/machine.js";
import type { StationRestart } from "../lib/nodeRestart";
import type { DesiredPoseView } from "../lib/robotPose";
import type { RobotPowerAction } from "../lib/robotPower.js";
import type { NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import type { StationRecheck, StationRejoinControl } from "./StationTileRecovery";

export interface StationPower {
  pending: boolean;
  press: (action: RobotPowerAction, label: string) => void;
  request?: RobotPowerRequest;
}

// What the administrator's and the robot operator's page both give a robot's card.
export interface TileCard {
  station: StationItem;
  node: NodeRef & Pick<CRDNode, "status">;
  labels?: Record<string, string>;
  zh: boolean;
  expanded: boolean;
  chosen: boolean;
  power: StationPower;
  liveEnabled: boolean;
  fps: CameraFps;
  onToggle: () => void;
  onChoose: (checked: boolean) => void;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
  onKeyDown: (event: KeyboardEvent<HTMLElement>) => void;
}

// What only the administrator's page knows of a robot, and does to it.
export interface StationAdmin {
  now: number;
  siteDataState: "loading" | "ready" | "unavailable";
  cluster?: ClusterSummary;
  siteNode?: SiteNode;
  cameraReport?: string;
  admission?: NodeAdmission;
  holderMachine?: Machine;
  powerNote?: string;
  restart?: StationRestart;
  recheck: StationRecheck;
  rejoin: StationRejoinControl;
}

// The robot as the administrator's pose and call buttons command it.
export interface TileCommands {
  commands: ReturnType<typeof useRobotCommands>;
  poseRobot: ControlledRobot;
  desiredPose?: DesiredPoseView;
}
