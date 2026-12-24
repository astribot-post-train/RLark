import type { ReactNode } from "react";

/** A bar as long as the value is of max; one without a value is marked missing. */
export function MetricTrack({ className, value, max, children }: {
  className: string;
  value?: number;
  max: number;
  children?: ReactNode;
}) {
  return (
    <span className={className} data-missing={value === undefined} aria-hidden="true">
      {value !== undefined && <i style={{ width: `${max > 0 ? (value / max) * 100 : 0}%` }} />}
      {children}
    </span>
  );
}

export function LinkMetricBar({ value, max, text }: { value?: number; max: number; text: string }) {
  return (
    <div className="station-stat-metric">
      <MetricTrack className="station-stat-track" value={value} max={max} />
      <strong>{text}</strong>
    </div>
  );
}
