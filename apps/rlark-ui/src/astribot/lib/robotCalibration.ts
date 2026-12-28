import type { ApiError } from "../../api.js";
import { bilingual, labelOf, type ZhEn } from "../i18n.js";

// A round's result as the application that calibrates wrote it. On a robot's Node (annotation rlark.io/robot-calibration) it
// is the calibration in force, with the round's id.
export interface CalibrationRecord {
  id?: string;
  date: string;
  cameras: Record<string, { correction: number[][]; residual_mm?: number | null }>;
  // The cameras that failed in this round, with why; one of them may keep an earlier correction in cameras.
  rejected?: Record<string, string> | null;
}

export interface CalibrationRound {
  id: string;
  place: string;
  holder: string;
  episode: string;
  code: string;
  method: string;
  created_by: string;
  started_at: string;
  // null while the round has no result.
  finished_at: string | null;
  passed: boolean;
  record: CalibrationRecord | null;
}

// One way the robot tried to take a pose; one its hands could not go has only target and refused.
export interface CalibrationTry {
  target?: Record<string, { xyz: number[]; rotation: number[][] }>;
  action?: number[][];
  state?: number[];
  measured?: number[];
  joints?: number[];
  tags?: Record<string, { id: number; pixels: number[][] }[]>;
  refused?: string;
}

export interface CalibrationPose {
  number: number;
  record: { tries?: CalibrationTry[]; read?: string[] };
  // Named <camera>_<try>.
  pictures: string[];
}

// The day the robot's cameras were calibrated, while the calibration in force passed.
export const calibratedOn = (labels?: Record<string, string>) => labels?.["rlark.io/calibrated"] ?? "";

export const calibratedCameras = ["head", "left_wrist", "right_wrist"];
const cameraNames: Record<string, ZhEn> = {
  head: ["头部", "Head"],
  left_wrist: ["左腕", "Left wrist"],
  right_wrist: ["右腕", "Right wrist"],
};
export const calibratedCameraName = (camera: string, zh: boolean) => labelOf(cameraNames, camera, zh);

// How far a 4x4 correction moves and turns its camera. The angle is taken from its sine and cosine both: the cosine
// alone says little of the small angles these are.
export function correctionSize([x, y, z]: number[][]) {
  const sine = Math.hypot(z[1] - y[2], x[2] - z[0], y[0] - x[1]);
  return {
    mm: Math.hypot(x[3], y[3], z[3]) * 1000,
    degrees: (Math.atan2(sine, x[0] + y[1] + z[2] - 1) * 180) / Math.PI,
  };
}

// Why a finished round's robot does not carry the label: the Gateway wants every camera corrected, none rejected, and
// the round's poses.
export function whyNotCalibrated({ cameras, rejected }: CalibrationRecord, zh: boolean) {
  const t = bilingual(zh);
  const failed = new Set([...Object.keys(rejected ?? {}), ...calibratedCameras.filter((camera) => !cameras[camera])]);
  if (!failed.size) return t("这一轮没有姿势记录，没法核对", "the round has no poses to check it by");
  const names = [...failed].map((camera) => calibratedCameraName(camera, zh)).join(t("、", ", "));
  return t(`${names}相机不合格`, `failed cameras: ${names}`);
}

export function calibrationReadError(reason: unknown, zh: boolean) {
  const t = bilingual(zh);
  const { status, body, message } = reason as ApiError;
  if (status === 409)
    return t(
      "还没读到这台机器人本体的序列号，标定记录按序列号存，暂时查不到。",
      "The serial of the robot's body is not known yet, and its calibrations are kept under it.",
    );
  if (status === 404 && (body as { code?: string }).code === "NOT_CONFIGURED")
    return t("网关没有接数据库，不保存标定记录。", "The Gateway has no database, so it keeps no calibrations.");
  return message;
}
