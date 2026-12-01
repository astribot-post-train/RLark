import { useMemo } from "react";
import type { NetworkPathSamplesResponse, NetworkPathSummary } from "../../api";
import {
  extractTrendSeries,
  formatUtcClock,
  type NetworkTrendMetric,
} from "../../utils/networkObservability";

const WIDTH = 820;
const HEIGHT = 176;
const X0 = 64;
const X1 = WIDTH - 16;
const Y0 = 16;
const Y1 = HEIGHT - 28;

interface TrendChartProps {
  selectedPath: NetworkPathSummary | null;
  samples: NetworkPathSamplesResponse | null;
  metric: NetworkTrendMetric;
  zh: boolean;
}

export function TrendChart({
  selectedPath,
  samples,
  metric,
  zh,
}: TrendChartProps) {
  const series = useMemo(
    () => extractTrendSeries(samples?.points ?? [], metric),
    [samples, metric],
  );
  const segments = useMemo(() => {
    const step =
      series.points.length > 1 ? (X1 - X0) / (series.points.length - 1) : 0;
    let current = "";
    let stale = false;
    const result: Array<{ path: string; stale: boolean }> = [];
    series.points.forEach((point, index) => {
      if (point.value == null) {
        if (current) result.push({ path: current, stale });
        current = "";
        return;
      }
      const x = series.points.length === 1 ? (X0 + X1) / 2 : X0 + step * index;
      const ratio = series.maxValue
        ? Math.min(1, Math.max(0, point.value / series.maxValue))
        : 0;
      const y = Y1 - (Y1 - Y0) * ratio;
      if (!current || stale !== point.stale) {
        if (current) result.push({ path: current, stale });
        current = `M ${x.toFixed(1)} ${y.toFixed(1)}`;
        stale = point.stale;
      } else {
        current += ` L ${x.toFixed(1)} ${y.toFixed(1)}`;
      }
    });
    if (current) result.push({ path: current, stale });
    return result;
  }, [series]);
  const unit = metric === "rtt" ? " ms" : metric === "loss" ? "%" : " Mbps";
  const tickCount = Math.min(5, series.points.length);
  return (
    <div className="netobs-trend-wrap">
      {!selectedPath ? (
        <div className="netobs-empty-state">
          {zh
            ? "在拓扑或路径表中选择一条路径"
            : "Select a path in the topology or table"}
        </div>
      ) : !series.hasValues ? (
        <div className="netobs-empty-state">
          {zh
            ? "当前时间窗口没有可用样本点，缺失窗口显示为断线"
            : "No valid samples in this time range. Missing windows appear as gaps."}
        </div>
      ) : (
        <svg
          className="netobs-trend-svg"
          viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
          role="img"
          aria-label={
            zh
              ? `${selectedPath.source.name} → ${selectedPath.destination.name} 趋势图`
              : `Trend for ${selectedPath.source.name} to ${selectedPath.destination.name}`
          }
        >
          {[0, 1, 2, 3].map((index) => {
            const y = Y0 + ((Y1 - Y0) * index) / 3;
            const value = (series.maxValue ?? 0) * (1 - index / 3);
            return (
              <g key={index}>
                <line
                  x1={X0}
                  x2={X1}
                  y1={y}
                  y2={y}
                  className="netobs-trend-grid"
                />
                <text
                  x={X0 - 8}
                  y={y + 3}
                  textAnchor="end"
                  className="netobs-trend-label"
                >
                  {value.toFixed(value >= 10 ? 0 : 1)}
                  {unit}
                </text>
              </g>
            );
          })}
          {segments.map(({ path, stale }, index) => (
            <path
              key={index}
              d={path}
              className={`netobs-trend-line ${stale ? "stale" : ""}`}
            />
          ))}
          {series.points.map((point, index) => {
            if (point.value == null) return null;
            const x =
              series.points.length === 1
                ? (X0 + X1) / 2
                : X0 + ((X1 - X0) * index) / (series.points.length - 1);
            const ratio = series.maxValue
              ? Math.min(1, Math.max(0, point.value / series.maxValue))
              : 0;
            const y = Y1 - (Y1 - Y0) * ratio;
            return (
              <circle
                key={point.windowStart}
                cx={x}
                cy={y}
                r={3.5}
                className={`netobs-trend-point ${point.stale ? "stale" : ""}`}
                aria-label={`${point.value}${unit}`}
              />
            );
          })}
          {tickCount > 0 &&
            Array.from({ length: tickCount }, (_, index) => {
              const pointIndex =
                tickCount === 1
                  ? 0
                  : Math.round(
                      ((series.points.length - 1) * index) / (tickCount - 1),
                    );
              const point = series.points[pointIndex];
              if (!point) return null;
              const x =
                series.points.length === 1
                  ? (X0 + X1) / 2
                  : X0 + ((X1 - X0) * pointIndex) / (series.points.length - 1);
              return (
                <g key={point.windowStart}>
                  <line
                    x1={x}
                    x2={x}
                    y1={Y1}
                    y2={Y1 + 4}
                    className="netobs-trend-tick"
                  />
                  <text
                    x={x}
                    y={HEIGHT - 8}
                    textAnchor={
                      index === 0
                        ? "start"
                        : index === tickCount - 1
                          ? "end"
                          : "middle"
                    }
                    className="netobs-trend-label"
                  >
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
