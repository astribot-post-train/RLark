import { formatByteCount } from "./stationTelemetry.js";

const toTheSecond = { hour: "2-digit", minute: "2-digit", second: "2-digit" } as const;

// How the Station pages write a time, a round trip and a traffic count in the console's language; missing stands for a
// value there is none of.
export function stationFormatters(zh: boolean, rateDigits = 2) {
  const locale = zh ? "zh-CN" : "en";
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 });
  const dateTime = new Intl.DateTimeFormat(locale, { dateStyle: "short", timeStyle: "medium" });
  return {
    // Times of day to the second as the language writes them: in English on the 12-hour clock.
    clock: new Intl.DateTimeFormat(locale, toTheSecond),
    time: (value: string) => new Date(value).toLocaleTimeString(locale),
    stamp: (value?: string) =>
      value && Number.isFinite(Date.parse(value)) ? dateTime.format(new Date(value)) : "—",
    rtt: (ms?: number, missing = "—") => (ms === undefined ? missing : `${number.format(ms)} ms`),
    bytes: (value?: number) => formatByteCount(value, zh),
    rate: (value?: number, missing = "—") =>
      value === undefined ? missing : formatByteCount(value, zh, "/s", rateDigits),
  };
}

// The time of day something was read, reported or saved at, on the 24-hour clock: to the second, or short to the minute.
export const sampleClock = (zh: boolean, timeStyle: "medium" | "short" = "medium") =>
  new Intl.DateTimeFormat(zh ? "zh-CN" : "en-GB", { timeStyle });
