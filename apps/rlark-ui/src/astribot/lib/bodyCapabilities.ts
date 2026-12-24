import { cameraViewNames } from "./cameras.js";
import { bilingual, type ZhEn } from "../i18n.js";

export interface BodyCapabilities {
  version: number;
  model: string;
  variants: { id: string; cameras: string[] }[];
  jointGroups: {
    id: string;
    dimensions: number;
    positionUnit?: string;
    velocityUnit?: string;
  }[];
  endpoints: string[];
}

interface BodySample {
  id: string;
  state: "waiting" | "stale" | "live";
  ageSeconds?: number;
  sourceUnixSeconds?: number;
  frame?: string;
  position?: number[];
  velocity?: number[];
  quaternion?: number[];
}

export interface StationBodyState {
  state: "unsupported" | "unavailable" | "available";
  body?: string;
  capabilities?: BodyCapabilities;
  snapshot?: { joints: BodySample[]; endpoints: BodySample[] };
}

const partNames: Record<string, ZhEn> = {
  ...cameraViewNames,
  arm_left: ["左臂", "Left arm"],
  arm_right: ["右臂", "Right arm"],
  gripper_left: ["左夹爪", "Left gripper"],
  gripper_right: ["右夹爪", "Right gripper"],
};

export function partLabel(id: string, zh: boolean): string {
  return bilingual(zh)(...(partNames[id] ?? [id, id]));
}
