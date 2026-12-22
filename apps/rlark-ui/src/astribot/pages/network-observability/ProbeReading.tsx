import { bilingual } from "../../i18n";
import { stationFormatters } from "../../lib/stationFormat";
import type { StationTelemetryPath } from "../../lib/stationTelemetry";

// What the source's own probe of the path last said.
export function ProbeReading({ path, zh }: { path?: StationTelemetryPath; zh: boolean }) {
  const t = bilingual(zh);
  if (path?.connected === undefined) {
    return <span className="station-muted">{t("未探测", "Unmeasured")}</span>;
  }
  if (path.stale) return <span data-tone="stale">{t("探测已过期", "Probe stale")}</span>;
  if (!path.connected) return <span data-tone="failed">{t("探测失败", "Probe failed")}</span>;
  return (
    <span data-tone="good">
      {path.responseUs === undefined
        ? t("可达", "Reachable")
        : stationFormatters(zh).rtt(path.responseUs / 1000)}
    </span>
  );
}
