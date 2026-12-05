import {
  stationTrendPlot,
  type stationSegmentTrend,
  type StationTrendMetric,
} from "../../lib/stationTrends";

type Props = {
  samples: ReturnType<typeof stationSegmentTrend>;
  now: number;
  zh: boolean;
  formatRate: (value: number) => string;
  formatRtt: (value: number) => string;
};

const channels: {
  metric: StationTrendMetric;
  symbol: string;
  zh: string;
  en: string;
}[] = [
  { metric: "rtt", symbol: "RTT", zh: "HTTP RTT", en: "HTTP RTT" },
  { metric: "upload", symbol: "↑", zh: "上传速率", en: "Upload rate" },
  { metric: "download", symbol: "↓", zh: "下载速率", en: "Download rate" },
];

export function StationTrend({
  samples,
  now,
  zh,
  formatRate,
  formatRtt,
}: Props) {
  const time = new Intl.DateTimeFormat(zh ? "zh-CN" : "en", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
  return (
    <div className="station-trend">
      {channels.map(({ metric, symbol, zh: local, en }) => {
        const { path, points } = stationTrendPlot(samples, metric, now);
        const format = metric === "rtt" ? formatRtt : formatRate;
        const label = zh ? local : en;
        const latest = points.at(-1);
        const detail = latest
          ? `${label} · ${time.format(latest.time)} · ${format(latest.value)}`
          : `${label} · ${zh ? "暂无样本" : "No samples"}`;
        return (
          <div
            className="station-trend-channel"
            data-metric={metric}
            key={metric}
            title={detail}
          >
            <span aria-hidden="true">{symbol}</span>
            {latest ? (
              <svg viewBox="0 0 112 16" role="img" aria-label={detail}>
                <title>{detail}</title>
                <path className="station-trend-track" d="M 2 14 H 110" />
                <path className="station-trend-line" d={path} />
                {points.map(({ x, y, value, time: at }) => (
                  <circle key={at} cx={x} cy={y} r={1.45}>
                    <title>
                      {time.format(at)} · {format(value)}
                    </title>
                  </circle>
                ))}
              </svg>
            ) : (
              <span className="station-muted" aria-label={detail}>
                —
              </span>
            )}
          </div>
        );
      })}
    </div>
  );
}
