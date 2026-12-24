import { useState } from "react";
import type { HostHistory, HostMetric } from "../api";
import { bilingual } from "../i18n";

const VIEW_WIDTH = 1000;
const VIEW_HEIGHT = 180;

export function formatMetric(value: number | null | undefined, metric: HostMetric) {
  return value == null ? "—" : value.toFixed(1) + (metric === "temperature" ? "°C" : "%");
}

// The scale ends at 100, and further up in steps of 20 for a CPU hotter than that.
function scaleTop(values: HostHistory["values"], metric: HostMetric) {
  if (metric !== "temperature") return 100;
  return Math.max(100, ...values.map((value) => Math.ceil((value ?? 0) / 20) * 20));
}

function TrendPlot({
  values,
  top,
  index,
  color,
  label,
}: {
  values: HostHistory["values"];
  top: number;
  index: number;
  color: string;
  label: string;
}) {
  const x = (i: number) => (VIEW_WIDTH * i) / (values.length - 1);
  const y = (value: number) => VIEW_HEIGHT * (1 - value / top);
  // A gap in the samples breaks the line; a sample between two gaps is drawn as a dot.
  const line = values
    .map((value, i) =>
      value == null ? "" : `${values[i - 1] == null ? "M" : "L"}${x(i)},${y(value)}`,
    )
    .join(" ");
  return (
    <svg
      viewBox={`0 0 ${VIEW_WIDTH} ${VIEW_HEIGHT}`}
      preserveAspectRatio="none"
      role="img"
      aria-label={label}
    >
      {[0, 45, 90, 135, 180].map((height) => (
        <path
          key={height}
          d={`M0 ${height} H${VIEW_WIDTH}`}
          stroke="var(--line)"
          strokeDasharray="4 4"
        />
      ))}
      <path
        d={line}
        fill="none"
        stroke={color}
        strokeWidth="2"
        vectorEffect="non-scaling-stroke"
      />
      {values.map((value, i) =>
        value != null && values[i - 1] == null && values[i + 1] == null ? (
          <circle key={i} cx={x(i)} cy={y(value)} r="3" fill={color} />
        ) : null,
      )}
      <path d={`M${x(index)} 0 V${VIEW_HEIGHT}`} stroke={color} opacity=".55" />
    </svg>
  );
}

// Lies over the plot: the sample under the pointer, or the one the keyboard moved to, is picked.
function TimeScrubber({
  label,
  valueText,
  last,
  index,
  onPick,
}: {
  label: string;
  valueText: string;
  last: number;
  index: number;
  onPick: (index: number) => void;
}) {
  return (
    <input
      type="range"
      aria-label={label}
      aria-valuetext={valueText}
      min={0}
      max={last}
      value={index}
      onChange={(event) => onPick(Number(event.target.value))}
      onPointerMove={(event) => {
        const bounds = event.currentTarget.getBoundingClientRect();
        const share = (event.clientX - bounds.left) / bounds.width;
        onPick(Math.max(0, Math.round(last * share)));
      }}
    />
  );
}

const clockTime = (seconds: number, zh: boolean) =>
  new Date(seconds * 1000).toLocaleTimeString(zh ? "zh-CN" : "en-GB", {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });

function Scale({ top, unit }: { top: number; unit: string }) {
  return (
    <div className="host-scale">
      {[4, 3, 2, 1, 0].map((i) => (
        <span key={i}>
          {(top * i) / 4}
          {unit}
        </span>
      ))}
    </div>
  );
}

export function StationHardwareTrend({
  series,
  metric,
  color,
  zh,
}: {
  series: HostHistory;
  metric: HostMetric;
  color: string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const [point, setPoint] = useState<number>();
  const { values, start, step } = series;
  const last = values.length - 1;
  if (last < 1 || values.every((value) => value === null)) {
    return <p>{t("此时段暂无样本", "No samples in this period")}</p>;
  }

  const time = (i: number) => clockTime(start + step * i, zh);
  const top = scaleTop(values, metric);
  const index = Math.min(point ?? last, last);
  const reading = formatMetric(values[index], metric);
  return (
    <div className="host-plot">
      <Scale top={top} unit={metric === "temperature" ? "°" : "%"} />
      <div>
        <output>
          {time(index)} · {reading}
        </output>
        <TrendPlot
          values={values}
          top={top}
          index={index}
          color={color}
          label={t("历史趋势", "Historical trend")}
        />
        <TimeScrubber
          label={t("查看时间点", "Inspect time")}
          valueText={`${time(index)} ${reading}`}
          last={last}
          index={index}
          onPick={setPoint}
        />
        <div className="host-ticks">
          {[0, 1, 2, 3, 4].map((i) => (
            <span key={i}>{time(Math.round((last * i) / 4))}</span>
          ))}
        </div>
      </div>
    </div>
  );
}
