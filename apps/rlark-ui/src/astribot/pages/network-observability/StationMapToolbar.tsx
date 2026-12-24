import type { RefObject } from "react";
import { Maximize, Minus, Plus } from "lucide-react";
import { bilingual } from "../../i18n";
import { FullscreenButton } from "./FullscreenButton";
import { stationLinkStatuses } from "./linkText";

function ZoomControl({ zoom, zh, onZoom }: {
  zoom: number;
  zh: boolean;
  onZoom: (percent: number) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="station-map-zoom" role="group" aria-label={t("缩放", "Zoom")}>
      <button
        type="button"
        aria-label={t("缩小", "Zoom out")}
        disabled={zoom <= 60}
        onClick={() => onZoom(zoom - 20)}
      >
        <Minus size={15} />
      </button>
      <button
        type="button"
        aria-label={t("恢复默认缩放", "Reset zoom")}
        onClick={() => onZoom(100)}
      >
        <Maximize size={14} />
        {zoom}%
      </button>
      <button
        type="button"
        aria-label={t("放大", "Zoom in")}
        disabled={zoom >= 180}
        onClick={() => onZoom(zoom + 20)}
      >
        <Plus size={15} />
      </button>
    </div>
  );
}

export function StationMapToolbar({
  mapRef,
  siteCount,
  linkCount,
  alerts,
  zoom,
  zh,
  onAlerts,
  onZoom,
}: {
  mapRef: RefObject<HTMLElement | null>;
  siteCount: number;
  linkCount: number;
  alerts: boolean;
  zoom: number;
  zh: boolean;
  onAlerts: (alerts: boolean) => void;
  onZoom: (percent: number) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="station-map-toolbar">
      <div className="station-map-filters">
        <span>
          {t(
            `${siteCount} 个站点 · ${linkCount} 组站间链路`,
            `${siteCount} sites · ${linkCount} inter-site links`,
          )}
        </span>
        <button type="button" aria-pressed={alerts} onClick={() => onAlerts(!alerts)}>
          {t("仅看异常", "Show issues only")}
        </button>
      </div>
      <div className="station-map-tools">
        <ZoomControl zoom={zoom} zh={zh} onZoom={onZoom} />
        <FullscreenButton target={mapRef} zh={zh} />
      </div>
    </div>
  );
}

export function StationMapLegend({ zh }: { zh: boolean }) {
  const t = bilingual(zh);
  return (
    <div
      className="station-map-legend"
      role="group"
      aria-label={t("站间链路颜色图例", "Inter-site link color legend")}
    >
      <strong>{t("链路状态", "Link status")}</strong>
      <ul>
        {Object.entries(stationLinkStatuses).map(([tone, status]) => (
          <li key={tone} data-tone={tone}>
            <i aria-hidden="true" />
            {t(...status)}
          </li>
        ))}
      </ul>
      <small>
        {t(
          "按上报方向汇总，超过 2 分钟未更新标为过期。",
          "Grouped by reported direction. Reports expire after 2 minutes.",
        )}
      </small>
    </div>
  );
}
