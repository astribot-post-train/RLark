import { bilingual } from "../i18n.js";
import { formatMilliseconds } from "./format.js";

// site-nodes clock: Off is further off than max_offset_ms, Unknown is not measured now (reason). A clock more than
// one phc2sys sets is Unknown with a reason that starts with "Contested" (astribot/station/controller/clock.go).
export interface NodeClock {
  state: "Aligned" | "Off" | "Unknown";
  since: string;
  reason?: string;
  offset_ms: number;
  round_trip_ms: number;
  max_offset_ms: number;
  measured_at?: string;
}

export function nodeClockContested(clock: NodeClock): boolean {
  return clock.state === "Unknown" && Boolean(clock.reason?.startsWith("Contested"));
}

export function nodeClockLine(clock: NodeClock, zh: boolean): string {
  const t = bilingual(zh);
  if (nodeClockContested(clock))
    return t("不准：不止一个 phc2sys 在改系统时钟", "Contested: more than one phc2sys sets it");
  if (clock.state === "Unknown") return t("测不到", "Not measured");
  const offset = (clock.offset_ms < 0 ? "−" : "+") + formatMilliseconds(Math.abs(clock.offset_ms));
  if (clock.state === "Aligned") return offset;
  return t(`偏差 ${offset}，超过 ${clock.max_offset_ms} ms`, `${offset}, over ${clock.max_offset_ms} ms`);
}
