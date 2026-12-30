// Helpers for the robot NIC clock annotation (`rlark.io/clock-report`) and label
// (`rlark.io/clock-state`), matching the fields written by `astribot/s1u/clock/clock.py`.
import { bilingual, labelOf, type ZhEn } from "../i18n.js";
import { parseJSON } from "./parseJSON.js";

export const CLOCK_STATE_LABEL = "rlark.io/clock-state";
export const CLOCK_REPORT_ANNOTATION = "rlark.io/clock-report";
// Fleet admission gate: offsets beyond ±20 ms require operator attention.
export const CLOCK_OFFSET_LIMIT_MS = 20;

export type ClockState =
  | "locked"
  | "slewing"
  | "imprecise"
  | "contested"
  | "no_source"
  | "unreachable"
  | "no_hardware_clock"
  | "removed"
  | "";

export interface ClockReport {
  state: ClockState;
  offset_ms?: number;
  round_trip_ms?: number;
  frequency_ppm?: number;
  source?: string;
  device?: string;
  at?: number;
  contested?: number;
  surplus?: number;
}

export type ClockTone = "ok" | "warn" | "danger" | "muted";

interface RawClockReport {
  offset_ms?: unknown;
  round_trip_ms?: unknown;
  frequency_ppm?: unknown;
  state?: unknown;
  source?: unknown;
  device?: unknown;
  at?: unknown;
  contested?: unknown;
  surplus?: unknown;
}

const KNOWN_CLOCK_STATES = new Set<string>([
  "locked",
  "slewing",
  "imprecise",
  "contested",
  "no_source",
  "unreachable",
  "no_hardware_clock",
  "removed",
]);

function finiteNumber(value: unknown): number | undefined {
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
}

function normalizeState(raw: unknown): ClockState {
  if (typeof raw !== "string") return "";
  const trimmed = raw.trim();
  return KNOWN_CLOCK_STATES.has(trimmed) ? (trimmed as ClockState) : "";
}

export function parseClockReport(
  reportAnnotation?: string,
  stateLabel?: string,
): ClockReport | undefined {
  const raw = parseJSON<RawClockReport | undefined>(reportAnnotation, undefined);
  const rawState = normalizeState(stateLabel) || normalizeState(raw?.state);
  if (!raw && !rawState) return undefined;

  const offset_ms = finiteNumber(raw?.offset_ms);
  const round_trip_ms = finiteNumber(raw?.round_trip_ms);
  const frequency_ppm = finiteNumber(raw?.frequency_ppm);
  const at = finiteNumber(raw?.at);
  const contested = finiteNumber(raw?.contested);
  const surplus = finiteNumber(raw?.surplus);
  const source = typeof raw?.source === "string" && raw.source ? raw.source : undefined;
  const device = typeof raw?.device === "string" && raw.device ? raw.device : undefined;

  return {
    state: rawState,
    offset_ms,
    round_trip_ms,
    frequency_ppm,
    source,
    device,
    at,
    contested,
    surplus,
  };
}

export function readNodeClock(node?: {
  metadata?: { labels?: Record<string, string>; annotations?: Record<string, string> };
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
}): ClockReport | undefined {
  if (!node) return undefined;
  const labels = node.metadata?.labels ?? node.labels;
  const annotations = node.metadata?.annotations ?? node.annotations;
  return parseClockReport(annotations?.[CLOCK_REPORT_ANNOTATION], labels?.[CLOCK_STATE_LABEL]);
}

export function isClockOffsetOutOfRange(
  offsetMs: number | undefined,
  limitMs = CLOCK_OFFSET_LIMIT_MS,
): boolean {
  return typeof offsetMs === "number" && Number.isFinite(offsetMs) && Math.abs(offsetMs) > limitMs;
}

export function formatClockOffset(
  offsetMs: number | undefined,
  options?: { signed?: boolean; compact?: boolean; decimals?: number },
): string {
  if (typeof offsetMs !== "number" || !Number.isFinite(offsetMs)) return "—";
  const signed = options?.signed ?? true;
  const sign = signed ? (offsetMs < 0 ? "-" : "+") : "";
  const abs = Math.abs(offsetMs);
  if (options?.compact && abs >= 1000) {
    return `${sign}${(abs / 1000).toFixed(1)}s`;
  }
  const decimals = options?.decimals ?? (options?.compact ? 2 : 3);
  return `${sign}${abs.toFixed(decimals)} ms`;
}

export function formatClockMetric(value: number | undefined, unit: string, decimals = 3): string {
  if (typeof value !== "number" || !Number.isFinite(value)) return "—";
  return `${value.toFixed(decimals)} ${unit}`;
}

const clockStateLabels: Record<Exclude<ClockState, "">, ZhEn> = {
  locked: ["已锁定", "Locked"],
  slewing: ["调速中", "Slewing"],
  imprecise: ["链路抖动", "Imprecise"],
  contested: ["时钟冲突", "Contested"],
  no_source: ["无时间源", "No source"],
  unreachable: ["时间源不可达", "Unreachable"],
  no_hardware_clock: ["无网卡时钟", "No PHC"],
  removed: ["已移除", "Removed"],
};

export function clockStateLabel(state: ClockState, zh: boolean): string {
  if (!state) return bilingual(zh)("未上报", "No data");
  return labelOf(clockStateLabels, state, zh);
}

export function clockTone(report: ClockReport | undefined, limitMs = CLOCK_OFFSET_LIMIT_MS): ClockTone {
  if (!report) return "muted";
  if (report.state === "contested" || (report.contested ?? 0) > 1) return "danger";
  if (isClockOffsetOutOfRange(report.offset_ms, limitMs)) return "warn";
  if (report.state === "slewing" || report.state === "imprecise") return "warn";
  if (
    report.state === "unreachable" ||
    report.state === "no_source" ||
    report.state === "no_hardware_clock"
  ) {
    return "danger";
  }
  if (report.state === "locked") return "ok";
  return "muted";
}

export interface FleetClockSummary {
  sampleCount: number;
  lockedCount: number;
  overLimitCount: number;
  contestedCount: number;
  p95OffsetMs?: number;
  maxOffsetMs?: number;
  maxNodeName?: string;
}

export function summarizeFleetClock(
  entries: Array<{ name: string; report?: ClockReport }>,
  limitMs = CLOCK_OFFSET_LIMIT_MS,
): FleetClockSummary {
  const offsets: Array<{ name: string; abs: number }> = [];
  let lockedCount = 0;
  let overLimitCount = 0;
  let contestedCount = 0;

  for (const { name, report } of entries) {
    if (!report) continue;
    if (report.state === "locked") lockedCount += 1;
    if (report.state === "contested" || (report.contested ?? 0) > 1) contestedCount += 1;
    if (typeof report.offset_ms === "number" && Number.isFinite(report.offset_ms)) {
      const abs = Math.abs(report.offset_ms);
      offsets.push({ name, abs });
      if (abs > limitMs) overLimitCount += 1;
    }
  }

  offsets.sort((a, b) => a.abs - b.abs);
  const sampleCount = offsets.length;
  const p95OffsetMs = sampleCount
    ? offsets[Math.min(sampleCount - 1, Math.floor(sampleCount * 0.95))].abs
    : undefined;
  const maxEntry = sampleCount ? offsets[sampleCount - 1] : undefined;

  return {
    sampleCount,
    lockedCount,
    overLimitCount,
    contestedCount,
    p95OffsetMs,
    maxOffsetMs: maxEntry?.abs,
    maxNodeName: maxEntry?.name,
  };
}
