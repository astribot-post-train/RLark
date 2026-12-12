import { useId, useState, type ReactNode } from "react";
import { ArrowLeft, ArrowRight } from "lucide-react";
import {
  stationLinkPlotStart,
  stationDisplayDirection,
  stationLinkStatuses,
  stationLinkTrendMetrics,
  type StationLinkHistory,
  type StationLinkPoint,
  type StationMapTone,
} from "./stationMap";

type Link = {
  id: string;
  label: string;
  sites: string[];
  reverse: boolean;
  tone: StationMapTone;
};
type Metric = "outbound" | "inbound" | "maxRttMs";
type Series = { key: Metric; label: string };

function LinkHistory({
  samples,
  now,
  reading,
  zh,
  clock,
  formatRate,
  formatRtt,
}: {
  samples: StationLinkPoint[];
  now: number;
  reading?: StationLinkPoint;
  zh: boolean;
  clock: Intl.DateTimeFormat;
  formatRate: (rate: number) => string;
  formatRtt: (ms: number) => string;
}) {
  const start = stationLinkPlotStart(samples, now);
  const x = (at: number) => (100 * (at - start)) / (now - start);
  const trendMetrics = stationLinkTrendMetrics(samples);
  const tracks = [
    {
      title: zh ? "流量" : "Traffic",
      series: [
        { key: "outbound", label: zh ? "出站" : "Outbound" },
        { key: "inbound", label: zh ? "入站" : "Inbound" },
      ] as Series[],
      format: formatRate,
    },
    {
      title: "HTTP RTT",
      series: [{ key: "maxRttMs", label: "HTTP RTT" }] as Series[],
      format: formatRtt,
    },
  ].filter(({ series }) =>
    series.some(({ key }) => trendMetrics.includes(key)),
  );
  const hasReading = samples.some(
    ({ outbound, inbound, maxRttMs }) =>
      outbound !== undefined || inbound !== undefined || maxRttMs !== undefined,
  );
  return (
    <section
      className="station-link-history"
      aria-label={
        zh ? "近 5 分钟链路趋势" : "Link trends in the last 5 minutes"
      }
    >
      <header>
        <h4>
          {zh ? "近 5 分钟链路趋势" : "Link trends in the last 5 minutes"}
        </h4>
        {tracks.length > 0 && (
          <span>
            {zh ? `${samples.length} 次采样` : `${samples.length} samples`}
          </span>
        )}
      </header>
      {!tracks.length ? (
        <p className="station-history-empty">
          {hasReading
            ? zh
              ? "等待下一次有效采样"
              : "Waiting for the next valid sample"
            : zh
              ? "暂无有效采样"
              : "No valid samples yet"}
        </p>
      ) : (
        <>
          {tracks.map(({ title, series, format }) => {
            const maximum = Math.max(
              0,
              ...samples.flatMap((point) =>
                series.map(({ key }) => point[key] ?? 0),
              ),
            );
            const traces = series.map(({ key, label }) => {
              let last: number | undefined;
              let line = "";
              const points = samples.flatMap((point) => {
                const value = point[key];
                if (value === undefined) {
                  last = undefined;
                  return [];
                }
                const cx = x(point.time);
                const cy = maximum ? 100 - (value / maximum) * 100 : 100;
                line += `${last === undefined || point.time - last > 65_000 ? "M" : "L"} ${cx} ${cy} `;
                last = point.time;
                return [{ cx, cy, value, time: point.time }];
              });
              return { key, label, line, points };
            });
            return (
              <div className="station-history-track" key={title}>
                <div className="station-history-scale">
                  <strong>{title}</strong>
                  <small>{format(maximum)}</small>
                </div>
                <div
                  className="station-chart-plot"
                  role="img"
                  aria-label={title}
                >
                  <svg
                    viewBox="0 0 100 100"
                    preserveAspectRatio="none"
                    aria-hidden="true"
                  >
                    {reading && (
                      <path
                        className="station-chart-marker"
                        d={`M ${x(reading.time)} 0 V 100`}
                      />
                    )}
                    {traces.map(({ key, line }) => (
                      <path
                        key={key}
                        data-direction={key}
                        className="station-chart-line"
                        d={line}
                      />
                    ))}
                  </svg>
                  {traces.flatMap(({ key, label, points }) =>
                    points.map((p) => (
                      <i
                        key={`${key}/${p.time}`}
                        data-direction={key}
                        className="station-chart-point"
                        data-active={reading?.time === p.time}
                        style={{ left: `${p.cx}%`, top: `${p.cy}%` }}
                        title={`${label} · ${clock.format(p.time)} · ${format(p.value)}`}
                      />
                    )),
                  )}
                </div>
              </div>
            );
          })}
          <div className="station-chart-times" aria-hidden="true">
            <span>{clock.format(start)}</span>
            <span>{clock.format(now)}</span>
          </div>
        </>
      )}
    </section>
  );
}

export function StationLinkTrends({
  links,
  selected,
  onSelect,
  history,
  now,
  zh,
  formatRate,
  formatRtt,
  children,
}: {
  links: Link[];
  selected?: string;
  onSelect: (id: string) => void;
  history?: StationLinkHistory;
  now: number;
  zh: boolean;
  formatRate: (rate: number) => string;
  formatRtt: (ms: number) => string;
  children?: ReactNode;
}) {
  const id = useId();
  const [selection, setSelection] = useState({ link: "", time: "" });
  const active =
    links.find((link) => link.id === selected) ??
    links.find(({ id }) =>
      history
        ?.get(id)
        ?.points.some(
          (point) =>
            point.traffic !== undefined && point.maxRttMs !== undefined,
        ),
    ) ??
    links.find(({ id }) =>
      history
        ?.get(id)
        ?.points.some(
          (point) =>
            point.traffic !== undefined || point.maxRttMs !== undefined,
        ),
    ) ??
    links[0];
  if (!active) return null;
  const samples = (history?.get(active.id)?.points ?? []).map((point) =>
    stationDisplayDirection(point, active.reverse),
  );
  const picked = samples.find(
    (point) =>
      selection.link === active.id && String(point.time) === selection.time,
  );
  const latest = samples.at(-1);
  const reading = picked ?? latest;
  const [from, to] = active.sites;
  const clock = new Intl.DateTimeFormat(zh ? "zh-CN" : "en-GB", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
  const noSample = zh ? "无样本" : "No sample";
  const maximum = Math.max(reading?.outbound ?? 0, reading?.inbound ?? 0);
  const directions = [
    {
      key: "outbound",
      title: zh ? "出站" : "Outbound",
      rate: reading?.outbound,
      from,
      to,
    },
    {
      key: "inbound",
      title: zh ? "入站" : "Inbound",
      rate: reading?.inbound,
      from: to,
      to: from,
    },
  ] as const;
  return (
    <section className="station-link-diagnosis" aria-labelledby={id}>
      <header className="station-link-chart-head">
        <div>
          <h3 id={id}>{zh ? "链路诊断" : "Link diagnostics"}</h3>
          <span className="station-link-state" data-tone={active.tone}>
            {stationLinkStatuses[active.tone][zh ? 0 : 1]}
          </span>
        </div>
        <div className="station-link-chart-controls">
          <select
            aria-label={zh ? "选择链路" : "Select link"}
            value={active.id}
            onChange={(event) => onSelect(event.target.value)}
          >
            {links.map((link) => (
              <option key={link.id} value={link.id}>
                {link.label}
              </option>
            ))}
          </select>
          {samples.length > 1 && (
            <select
              aria-label={zh ? "选择链路采样时间" : "Select link sample time"}
              value={picked ? selection.time : ""}
              onChange={(event) =>
                setSelection({ link: active.id, time: event.target.value })
              }
            >
              <option value="">
                {zh ? "最新" : "Latest"} {latest && clock.format(latest.time)}
              </option>
              {samples.map((sample) => (
                <option key={sample.time} value={sample.time}>
                  {clock.format(sample.time)}
                </option>
              ))}
            </select>
          )}
        </div>
      </header>
      <div
        className="station-link-readout"
        aria-label={zh ? "链路流量与时延" : "Link traffic and latency"}
      >
        <div className="station-flow-readout">
          {directions.map(({ key, title, rate, from, to }) => (
            <div className="station-flow-row" key={key} data-direction={key}>
              <div className="station-flow-names">
                <span>{title}</span>
                <strong>
                  {from}
                  <ArrowRight size={13} aria-hidden="true" />
                  {to}
                </strong>
              </div>
              <strong className="station-flow-value">
                {rate === undefined ? noSample : formatRate(rate)}
              </strong>
              <div
                className="station-flow-track"
                data-missing={rate === undefined}
                aria-hidden="true"
              >
                {rate !== undefined && (
                  <i
                    style={{
                      width: `${maximum > 0 ? (100 * rate) / maximum : 0}%`,
                    }}
                  />
                )}
                {key === "outbound" ? (
                  <ArrowRight size={13} />
                ) : (
                  <ArrowLeft size={13} />
                )}
              </div>
            </div>
          ))}
        </div>
        <div className="station-latency-readout">
          <span>{zh ? "最高 HTTP RTT" : "Highest HTTP RTT"}</span>
          <strong>
            {reading?.maxRttMs === undefined
              ? noSample
              : formatRtt(reading.maxRttMs)}
          </strong>
          <small>{zh ? "丢包率未采集" : "Packet loss not measured"}</small>
        </div>
      </div>
      {children}
      <LinkHistory
        samples={samples}
        now={now}
        reading={reading}
        zh={zh}
        clock={clock}
        formatRate={formatRate}
        formatRtt={formatRtt}
      />
    </section>
  );
}

export function StationLinkHealth({
  links,
  zh,
}: {
  links: { tone: StationMapTone }[];
  zh: boolean;
}) {
  const id = useId();
  if (!links.length) return null;
  const counts = Object.entries(stationLinkStatuses).map(
    ([tone, [cn, en]]) => ({
      tone,
      label: zh ? cn : en,
      count: links.filter((link) => link.tone === tone).length,
    }),
  );
  let start = 0;
  const slices = counts.flatMap(({ tone, count }) => {
    if (!count) return [];
    const end = start + (count / links.length) * 100;
    const slice = `var(--station-${tone}) ${start}% ${end}%`;
    start = end;
    return [slice];
  });
  return (
    <section className="station-link-health" aria-labelledby={id}>
      <h3 id={id}>{zh ? "链路状态分布" : "Link status breakdown"}</h3>
      <div className="station-link-health-body">
        <div
          className="station-link-donut"
          style={{ background: `conic-gradient(${slices.join(",")})` }}
        >
          <div>
            <strong>{links.length}</strong>
            <small>{zh ? "链路组" : "Link groups"}</small>
          </div>
        </div>
        <ul>
          {counts.map(({ tone, label, count }) => (
            <li key={tone} data-tone={tone}>
              <span>{label}</span>
              <strong>{count}</strong>
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}
