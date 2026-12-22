import { useState } from "react";
import {
  stationTrendPlot,
  stationTrendWindowMs,
  type stationSegmentTrend,
  type StationTrendMetric,
} from "../../lib/stationTrends";
import "./station-trend.css";

type Props = {
  samples: ReturnType<typeof stationSegmentTrend>;
  now: number;
  zh: boolean;
  formatRate: (value: number) => string;
  formatRtt: (value: number) => string;
};

const channels: { metric: StationTrendMetric; zh: string; en: string }[] = [
  { metric: "rtt", zh: "HTTP RTT", en: "HTTP RTT" },
  { metric: "upload", zh: "上传速率", en: "Upload" },
  { metric: "download", zh: "下载速率", en: "Download" },
];

export function StationTrend({
  samples,
  now,
  zh,
  formatRate,
  formatRtt,
}: Props) {
  const [selectedTime, setSelectedTime] = useState("");
  const time = new Intl.DateTimeFormat(zh ? "zh-CN" : "en", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
  const recent = samples.filter(
    (sample) => sample.time >= now - stationTrendWindowMs && sample.time <= now,
  );
  const selected = recent.find(
    (sample) => String(sample.time) === selectedTime,
  );
  const reading = selected ?? recent.at(-1);
  return (
    <div className="station-trend">
      <div className="station-trend-head">
        <strong>{zh ? "近 5 分钟趋势" : "Last 5 minutes"}</strong>
        {recent.length > 1 ? (
          <select
            aria-label={zh ? "选择采样时间" : "Select sample time"}
            value={selected ? selectedTime : ""}
            onChange={(event) => setSelectedTime(event.target.value)}
          >
            <option value="">
              {zh ? "最新" : "Latest"} {time.format(recent.at(-1)!.time)}
            </option>
            {recent.map((sample) => (
              <option key={sample.time} value={sample.time}>
                {time.format(sample.time)}
              </option>
            ))}
          </select>
        ) : (
          <small>
            {reading
              ? time.format(reading.time)
              : zh
                ? "暂无样本"
                : "No samples"}
          </small>
        )}
      </div>
      {channels.map(({ metric, zh: local, en }) => {
        const { path, points } = stationTrendPlot(recent, metric, now);
        const format = metric === "rtt" ? formatRtt : formatRate;
        const label = zh ? local : en;
        const readingValue = reading?.[metric];
        return (
          <div
            className="station-trend-channel"
            data-metric={metric}
            key={metric}
          >
            <span>{label}</span>
            <strong className="station-trend-value">
              {readingValue === undefined ? "—" : format(readingValue)}
            </strong>
            <svg
              viewBox="0 0 112 16"
              preserveAspectRatio="none"
              aria-hidden="true"
            >
              <path className="station-trend-track" d="M 2 14 H 110" />
              <path className="station-trend-line" d={path} />
              {points.map(({ x, y, value, time: at }) => (
                <circle
                  key={at}
                  cx={x}
                  cy={y}
                  r={at === reading?.time ? 2.5 : 1.25}
                >
                  <title>
                    {time.format(at)} · {format(value)}
                  </title>
                </circle>
              ))}
            </svg>
          </div>
        );
      })}
    </div>
  );
}
