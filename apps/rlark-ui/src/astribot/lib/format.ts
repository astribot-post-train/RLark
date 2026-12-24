// How every page of ours writes an amount of bytes, a span of time and how long ago something was.
import { bilingual } from "../i18n.js";

export const DAY_MS = 86_400_000;

// The registry pages write an image's size with their own unit names and a fixed number of digits.
const byteUnits = [
  { scale: 1024 ** 3, unit: "GiB", imageUnit: "GB", imageDigits: 2 },
  { scale: 1024 ** 2, unit: "MiB", imageUnit: "MB", imageDigits: 1 },
  { scale: 1024, unit: "KiB", imageUnit: "KB", imageDigits: 1 },
  { scale: 1, unit: "B", imageUnit: "B", imageDigits: 0 },
];

const byteUnitOf = (value: number) => byteUnits.find(({ scale }) => value >= scale) ?? byteUnits[3];

export function formatByteCount(
  value: number | undefined,
  zh: boolean,
  suffix = "",
  maximumFractionDigits = 2,
): string {
  if (value === undefined) return "—";
  const { scale, unit } = byteUnitOf(value);
  return `${(value / scale).toLocaleString(zh ? "zh-CN" : "en", { maximumFractionDigits })} ${unit}${suffix}`;
}

export function formatImageSize(bytes: number | undefined): string {
  if (bytes === undefined) return "—";
  const { scale, imageUnit, imageDigits } = byteUnitOf(bytes);
  return `${(bytes / scale).toFixed(imageDigits)} ${imageUnit}`;
}

export function formatMilliseconds(ms: number | undefined): string {
  if (ms === undefined) return "—";
  return ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(1)} s`;
}

const durationUnits: [seconds: number, zh: string, en: string][] = [
  [86400, "天", "d"],
  [3600, "小时", "h"],
  [60, "分钟", "m"],
  [1, "秒", "s"],
];

// "3 天 3 小时", "1h 30m", "12s": a span in its largest unit and, with parts 2, the next one unless it is zero.
export function formatDuration(seconds: number, zh: boolean, parts = 1): string {
  const t = bilingual(zh);
  const first = durationUnits.findIndex(([size]) => seconds >= size);
  let rest = Math.floor(seconds);
  const shown: string[] = [];
  for (const [size, zhUnit, enUnit] of durationUnits.slice(first < 0 ? -1 : first).slice(0, parts)) {
    const count = Math.floor(rest / size);
    rest -= count * size;
    if (count || !shown.length) shown.push(t(`${count} ${zhUnit}`, `${count}${enUnit}`));
  }
  return shown.join(" ");
}

// "12 秒前", "3h ago": how long ago, in as many units as formatDuration is asked for.
export const formatAgo = (seconds: number, zh: boolean, parts = 1) =>
  formatDuration(seconds, zh, parts) + bilingual(zh)("前", " ago");

// "12 秒前", "3h ago": how long ago a time was, in its largest unit, for every page of ours; "—" for none.
export function formatRelativeTime(value: string | undefined, now: number, zh: boolean) {
  const time = Date.parse(value ?? "");
  return Number.isNaN(time) ? "—" : formatAgo(Math.max(0, (now - time) / 1000), zh);
}

const two = (value: number) => String(value).padStart(2, "0");

// When a hub last saw a machine, in local time: the time alone today, with its date before.
export function seenTime(lastSeen: string | undefined, now: number): string {
  if (!lastSeen) return "—";
  const seen = new Date(lastSeen);
  const today = new Date(now);
  const time = `${two(seen.getHours())}:${two(seen.getMinutes())}`;
  if (seen.toDateString() === today.toDateString())
    return `${time}:${two(seen.getSeconds())}`;
  const date = `${two(seen.getMonth() + 1)}-${two(seen.getDate())} ${time}`;
  return seen.getFullYear() === today.getFullYear()
    ? date
    : `${seen.getFullYear()}-${date}`;
}

// How long no hub has seen the machine, in its largest unit.
export function unseenFor(
  lastSeen: string | undefined,
  now: number,
  zh: boolean,
): string {
  const seconds = (now - Date.parse(lastSeen ?? "")) / 1000;
  const t = bilingual(zh);
  if (!Number.isFinite(seconds)) return t("没有被看到过", "never seen");
  const span = formatDuration(seconds, zh);
  return t(`Hub 已 ${span}没看到`, `not seen by a hub for ${span}`);
}
