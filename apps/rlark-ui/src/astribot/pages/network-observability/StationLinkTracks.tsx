import { bilingual } from "../../i18n";
import {
  stationLinkPlotStart,
  stationLinkTrace,
  stationLinkTrendMetrics,
  type StationLinkMetric,
  type StationLinkPoint,
} from "./linkHistory";
import { formatByteRate, formatRttMs, linkWords } from "./stationMap";

type Plot = {
  start: number;
  now: number;
  samples: StationLinkPoint[];
  reading?: StationLinkPoint;
  clock: Intl.DateTimeFormat;
};
type Track = {
  title: string;
  series: { key: StationLinkMetric; label: string }[];
  format: (value: number) => string;
};

function linkTracks(samples: StationLinkPoint[], zh: boolean): Track[] {
  const t = bilingual(zh);
  const drawn = stationLinkTrendMetrics(samples);
  const tracks: Track[] = [
    {
      title: t("流量", "Traffic"),
      series: [
        { key: "outbound", label: t(...linkWords.outbound) },
        { key: "inbound", label: t(...linkWords.inbound) },
      ],
      format: (rate) => formatByteRate(rate, zh),
    },
    {
      title: "HTTP RTT",
      series: [{ key: "maxRttMs", label: "HTTP RTT" }],
      format: (ms) => formatRttMs(ms, zh),
    },
  ];
  return tracks.filter(({ series }) => series.some(({ key }) => drawn.includes(key)));
}

function TrackPlot({ track, plot }: { track: Track; plot: Plot }) {
  const { title, series, format } = track;
  const { start, now, samples, reading, clock } = plot;
  const x = (at: number) => (100 * (at - start)) / (now - start);
  const maximum = Math.max(
    0,
    ...samples.flatMap((point) => series.map(({ key }) => point[key] ?? 0)),
  );
  const traces = series.map(({ key, label }) => ({
    key,
    label,
    ...stationLinkTrace(samples, key, maximum, x),
  }));
  return (
    <div className="station-history-track">
      <div className="station-history-scale">
        <strong>{title}</strong>
        <small>{format(maximum)}</small>
      </div>
      <div className="station-chart-plot" role="img" aria-label={title}>
        <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
          {reading && (
            <path className="station-chart-marker" d={`M ${x(reading.time)} 0 V 100`} />
          )}
          {traces.map(({ key, line }) => (
            <path key={key} data-direction={key} className="station-chart-line" d={line} />
          ))}
        </svg>
        {traces.flatMap(({ key, label, points }) =>
          points.map(({ cx, cy, time, value }) => (
            <i
              key={`${key}/${time}`}
              data-direction={key}
              className="station-chart-point"
              data-active={reading?.time === time}
              style={{ left: `${cx}%`, top: `${cy}%` }}
              title={`${label} · ${clock.format(time)} · ${format(value)}`}
            />
          )),
        )}
      </div>
    </div>
  );
}

const hasReading = ({ outbound, inbound, maxRttMs }: StationLinkPoint) =>
  outbound !== undefined || inbound !== undefined || maxRttMs !== undefined;

/** The last five minutes of one link: its traffic and its RTT, each on a scale of its own. */
export function StationLinkTracks({
  samples,
  now,
  reading,
  zh,
  clock,
}: {
  samples: StationLinkPoint[];
  now: number;
  reading?: StationLinkPoint;
  zh: boolean;
  clock: Intl.DateTimeFormat;
}) {
  const t = bilingual(zh);
  const heading = t("近 5 分钟链路趋势", "Link trends in the last 5 minutes");
  const start = stationLinkPlotStart(samples, now);
  const tracks = linkTracks(samples, zh);
  return (
    <section className="station-link-history" aria-label={heading}>
      <header>
        <h4>{heading}</h4>
        {tracks.length > 0 && (
          <span>{t(`${samples.length} 次采样`, `${samples.length} samples`)}</span>
        )}
      </header>
      {!tracks.length ? (
        <p className="station-history-empty">
          {samples.some(hasReading)
            ? t("等待下一次有效采样", "Waiting for the next valid sample")
            : t("暂无有效采样", "No valid samples yet")}
        </p>
      ) : (
        <>
          {tracks.map((track) => (
            <TrackPlot
              key={track.title}
              track={track}
              plot={{ start, now, samples, reading, clock }}
            />
          ))}
          <div className="station-chart-times" aria-hidden="true">
            <span>{clock.format(start)}</span>
            <span>{clock.format(now)}</span>
          </div>
        </>
      )}
    </section>
  );
}
