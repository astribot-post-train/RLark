import { formatByteCount } from "./stationTelemetry.js";

// How the Station pages write a time, a round trip and a traffic count in the console's language.
export function stationFormatters(zh: boolean) {
  const locale = zh ? "zh-CN" : "en";
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 });
  const dateTime = new Intl.DateTimeFormat(locale, { dateStyle: "short", timeStyle: "medium" });
  return {
    stamp: (value?: string) =>
      value && Number.isFinite(Date.parse(value)) ? dateTime.format(new Date(value)) : "—",
    rtt: (ms: number) => `${number.format(ms)} ms`,
    bytes: (value?: number) => formatByteCount(value, zh),
    rate: (value?: number) => formatByteCount(value, zh, "/s"),
  };
}
