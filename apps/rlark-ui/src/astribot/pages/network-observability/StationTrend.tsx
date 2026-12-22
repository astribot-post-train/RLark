import { useState } from "react";
import { bilingual } from "../../i18n";
import { stationFormatters } from "../../lib/stationFormat";
import {
  stationTrendPlot,
  stationTrendWindowMs,
  type stationSegmentTrend,
  type StationTrendMetric,
} from "../../lib/stationTrends";
import "./station-trend.css";

type Samples = ReturnType<typeof stationSegmentTrend>;

function TrendChannel({
  metric,
  label,
  samples,
  reading,
  now,
  format,
  formatTime,
}: {
  metric: StationTrendMetric;
  label: string;
  samples: Samples;
  reading: Samples[number] | undefined;
  now: number;
  format: (value: number) => string;
  formatTime: (time: number) => string;
}) {
  const { path, points } = stationTrendPlot(samples, metric, now);
  const value = reading?.[metric];
  return (
    <div className="station-trend-channel" data-metric={metric}>
      <span>{label}</span>
      <strong className="station-trend-value">{value === undefined ? "—" : format(value)}</strong>
      <svg viewBox="0 0 112 16" preserveAspectRatio="none" aria-hidden="true">
        <path className="station-trend-track" d="M 2 14 H 110" />
        <path className="station-trend-line" d={path} />
        {points.map(({ x, y, value: pointValue, time }) => (
          <circle key={time} cx={x} cy={y} r={time === reading?.time ? 2.5 : 1.25}>
            <title>
              {formatTime(time)} · {format(pointValue)}
            </title>
          </circle>
        ))}
      </svg>
    </div>
  );
}

export function StationTrend({ samples, now, zh }: { samples: Samples; now: number; zh: boolean }) {
  const t = bilingual(zh);
  const [selectedTime, setSelectedTime] = useState("");
  const { rtt, rate } = stationFormatters(zh);
  const clock = new Intl.DateTimeFormat(zh ? "zh-CN" : "en", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
  const formatTime = (time: number) => clock.format(time);
  const recent = samples.filter(
    (sample) => sample.time >= now - stationTrendWindowMs && sample.time <= now,
  );
  const selected = recent.find((sample) => String(sample.time) === selectedTime);
  const latest = recent.at(-1);
  const channel = { samples: recent, reading: selected ?? latest, now, formatTime };
  return (
    <div className="station-trend">
      <div className="station-trend-head">
        <strong>{t("近 5 分钟趋势", "Last 5 minutes")}</strong>
        {latest && recent.length > 1 ? (
          <select
            aria-label={t("选择采样时间", "Select sample time")}
            value={selected ? selectedTime : ""}
            onChange={(event) => setSelectedTime(event.target.value)}
          >
            <option value="">
              {t("最新", "Latest")} {formatTime(latest.time)}
            </option>
            {recent.map((sample) => (
              <option key={sample.time} value={sample.time}>
                {formatTime(sample.time)}
              </option>
            ))}
          </select>
        ) : (
          <small>{latest ? formatTime(latest.time) : t("暂无样本", "No samples")}</small>
        )}
      </div>
      <TrendChannel metric="rtt" label="HTTP RTT" format={rtt} {...channel} />
      <TrendChannel metric="upload" label={t("上传速率", "Upload")} format={rate} {...channel} />
      <TrendChannel metric="download" label={t("下载速率", "Download")} format={rate} {...channel} />
    </div>
  );
}
