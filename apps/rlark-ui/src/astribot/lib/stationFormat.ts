import { formatByteCount } from "./stationTelemetry.js";

// How the Station pages write a time, a round trip and a traffic count in the console's language; missing stands for a
// value there is none of.
export function stationFormatters(zh: boolean, rateDigits = 2) {
  const locale = zh ? "zh-CN" : "en";
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 });
  const dateTime = new Intl.DateTimeFormat(locale, { dateStyle: "short", timeStyle: "medium" });
  return {
    stamp: (value?: string) =>
      value && Number.isFinite(Date.parse(value)) ? dateTime.format(new Date(value)) : "—",
    rtt: (ms?: number, missing = "—") => (ms === undefined ? missing : `${number.format(ms)} ms`),
    bytes: (value?: number) => formatByteCount(value, zh),
    rate: (value?: number, missing = "—") =>
      value === undefined ? missing : formatByteCount(value, zh, "/s", rateDigits),
  };
}

// The time of day a sample was taken at, to the second.
export const sampleClock = (locale: string) =>
  new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit", second: "2-digit" });
