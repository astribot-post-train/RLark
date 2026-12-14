import { useMemo } from "react";
import type { NetworkPathSamplesResponse, NetworkPathSummary } from "../../api";
import { bilingual } from "../i18n";
import {formatUtcClock, type NetworkTrendMetric} from "../lib/networkObservability";
import {extractTrendSeries} from "../lib/networkTopology.js";

const WIDTH = 440;
const HEIGHT = 176;
const X0 = 64;
const X1 = WIDTH - 16;
const Y0 = 16;
const Y1 = HEIGHT - 28;

interface TrendChartProps {
  selectedPath: NetworkPathSummary;
  samples: NetworkPathSamplesResponse | null;
  metric: NetworkTrendMetric;
  zh: boolean;
}

export function TrendChart({ selectedPath, samples, metric, zh }: TrendChartProps) {
  const t = bilingual(zh);
  const series = useMemo(() => extractTrendSeries(samples?.points ?? [], metric), [samples, metric]);
  const count = series.points.length;
  const xAt = (index: number) => (count === 1 ? (X0 + X1) / 2 : X0 + ((X1 - X0) * index) / (count - 1));
  const yAt = (value: number) => Y1 - (Y1 - Y0) * (series.maxValue ? Math.min(1, Math.max(0, value / series.maxValue)) : 0);
  // Consecutive valid points form one path; a gap or a stale/fresh switch
  // starts a new one so stale stretches can be drawn dashed.
  const segments: Array<{ path: string; stale: boolean }> = [];
  let current = "";
  let stale = false;
  series.points.forEach((point, index) => {
    if (point.value == null) {
      if (current) segments.push({ path: current, stale });
      current = "";
      return;
    }
    const xy = `${xAt(index).toFixed(1)} ${yAt(point.value).toFixed(1)}`;
    if (current && stale === point.stale) {
      current += ` L ${xy}`;
      return;
    }
    if (current) segments.push({ path: current, stale });
    current = `M ${xy}`;
    stale = point.stale;
  });
  if (current) segments.push({ path: current, stale });
  const unit = metric === "rtt" ? " ms" : metric === "loss" ? "%" : " Mbps";
  const tickCount = Math.min(3, count);
  return (
    <div className="netobs-trend-wrap">
      {!series.hasValues ? (
        <div className="netobs-empty-state">
          {t("当前时间窗口没有可用样本点，缺失窗口显示为断线", "No valid samples in this time range. Missing windows appear as gaps.")}
        </div>
      ) : (
        <svg
          className="netobs-trend-svg"
          viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
          role="img"
          aria-label={t(
            `${selectedPath.source.name} → ${selectedPath.destination.name} 趋势图`,
            `Trend for ${selectedPath.source.name} to ${selectedPath.destination.name}`,
          )}
        >
          {[0, 1, 2, 3].map((index) => {
            const y = Y0 + ((Y1 - Y0) * index) / 3;
            const value = (series.maxValue ?? 0) * (1 - index / 3);
            return (
              <g key={index}>
                <line x1={X0} x2={X1} y1={y} y2={y} className="netobs-trend-grid" />
                <text x={X0 - 8} y={y + 3} textAnchor="end" className="netobs-trend-label">
                  {value.toFixed(value >= 10 ? 0 : 1)}
                  {unit}
                </text>
              </g>
            );
          })}
          {segments.map(({ path, stale }, index) => (
            <path key={index} d={path} className={`netobs-trend-line ${stale ? "stale" : ""}`} />
          ))}
          {series.points.map((point, index) =>
            point.value == null ? null : (
              <circle
                key={point.windowStart}
                cx={xAt(index)}
                cy={yAt(point.value)}
                r={3.5}
                className={`netobs-trend-point ${point.stale ? "stale" : ""}`}
                aria-label={`${point.value}${unit}`}
              />
            ),
          )}
          {Array.from({ length: tickCount }, (_, index) => {
            const pointIndex = tickCount === 1 ? 0 : Math.round(((count - 1) * index) / (tickCount - 1));
            const point = series.points[pointIndex];
            const x = xAt(pointIndex);
            const anchor = index === 0 ? "start" : index === tickCount - 1 ? "end" : "middle";
            return (
              <g key={point.windowStart}>
                <line x1={x} x2={x} y1={Y1} y2={Y1 + 4} className="netobs-trend-tick" />
                <text x={x} y={HEIGHT - 8} textAnchor={anchor} className="netobs-trend-label">
                  {formatUtcClock(point.windowStart)}
                </text>
              </g>
            );
          })}
        </svg>
      )}
    </div>
  );
}
