import { useMemo } from "react";
import type { NetworkPathSamplesResponse, NetworkPathSummary } from "./api";
import { bilingual } from "../i18n";
import { formatUtcClock, type NetworkTrendMetric } from "../lib/networkObservability";
import { extractTrendSeries } from "../lib/networkTopology.js";

const WIDTH = 440;
const HEIGHT = 176;
const X0 = 64;
const X1 = WIDTH - 16;
const Y0 = 16;
const Y1 = HEIGHT - 28;
const GRID_STEPS = 3;

const unitOf: Record<NetworkTrendMetric, string> = { rtt: " ms", loss: "%", up: " Mbps", down: " Mbps" };

type TrendPoint = ReturnType<typeof extractTrendSeries>["points"][number];

const xOf = (index: number, count: number) =>
  count === 1 ? (X0 + X1) / 2 : X0 + ((X1 - X0) * index) / (count - 1);
const yOf = (value: number, maxValue: number) => Y1 - (Y1 - Y0) * (value / maxValue);

// Consecutive valid points form one path; a gap or a stale/fresh switch
// starts a new one so stale stretches can be drawn dashed.
function trendSegments(points: TrendPoint[], maxValue: number) {
  const segments: { path: string; stale: boolean }[] = [];
  points.forEach((point, index) => {
    if (point.value == null) return;
    const xy = `${xOf(index, points.length).toFixed(1)} ${yOf(point.value, maxValue).toFixed(1)}`;
    const previous = points[index - 1];
    const continues = previous?.value != null && previous.stale === point.stale;
    if (continues) segments[segments.length - 1].path += ` L ${xy}`;
    else segments.push({ path: `M ${xy}`, stale: point.stale });
  });
  return segments;
}

function TrendGrid({ maxValue, unit }: { maxValue: number; unit: string }) {
  return Array.from({ length: GRID_STEPS + 1 }, (_, index) => {
    const y = Y0 + ((Y1 - Y0) * index) / GRID_STEPS;
    const value = maxValue * (1 - index / GRID_STEPS);
    return (
      <g key={index}>
        <line x1={X0} x2={X1} y1={y} y2={y} className="netobs-trend-grid" />
        <text x={X0 - 8} y={y + 3} textAnchor="end" className="netobs-trend-label">
          {value.toFixed(value >= 10 ? 0 : 1)}
          {unit}
        </text>
      </g>
    );
  });
}

// The outer labels stay inside the chart.
function tickAnchor(index: number, last: number) {
  if (index === 0) return "start";
  return index === last ? "end" : "middle";
}

// The window starts under the axis: the first, the middle and the last one.
function TrendTicks({ points }: { points: TrendPoint[] }) {
  const last = points.length - 1;
  const ticks = new Set(points.length < 3 ? [0, last] : [0, Math.round(last / 2), last]);
  return [...ticks].map((index) => {
    const x = xOf(index, points.length);
    return (
      <g key={points[index].windowStart}>
        <line x1={x} x2={x} y1={Y1} y2={Y1 + 4} className="netobs-trend-tick" />
        <text x={x} y={HEIGHT - 8} textAnchor={tickAnchor(index, last)} className="netobs-trend-label">
          {formatUtcClock(points[index].windowStart)}
        </text>
      </g>
    );
  });
}

export function TrendChart({
  selectedPath,
  samples,
  metric,
  zh,
}: {
  selectedPath: NetworkPathSummary;
  samples: NetworkPathSamplesResponse | null;
  metric: NetworkTrendMetric;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const { points, maxValue } = useMemo(
    () => extractTrendSeries(samples?.points ?? [], metric),
    [samples, metric],
  );
  if (maxValue === null) {
    return (
      <div className="netobs-trend-wrap">
        <div className="netobs-empty-state">
          {t("当前时间窗口没有可用样本点，缺失窗口显示为断线", "No valid samples in this time range. Missing windows appear as gaps.")}
        </div>
      </div>
    );
  }
  const unit = unitOf[metric];
  const { source, destination } = selectedPath;
  return (
    <div className="netobs-trend-wrap">
      <svg
        className="netobs-trend-svg"
        viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
        role="img"
        aria-label={t(`${source.name} → ${destination.name} 趋势图`, `Trend for ${source.name} to ${destination.name}`)}
      >
        <TrendGrid maxValue={maxValue} unit={unit} />
        {trendSegments(points, maxValue).map(({ path, stale }, index) => (
          <path key={index} d={path} className={`netobs-trend-line ${stale ? "stale" : ""}`} />
        ))}
        {points.map((point, index) =>
          point.value == null ? null : (
            <circle
              key={point.windowStart}
              cx={xOf(index, points.length)}
              cy={yOf(point.value, maxValue)}
              r={3.5}
              className={`netobs-trend-point ${point.stale ? "stale" : ""}`}
              aria-label={`${point.value}${unit}`}
            />
          ),
        )}
        <TrendTicks points={points} />
      </svg>
    </div>
  );
}
