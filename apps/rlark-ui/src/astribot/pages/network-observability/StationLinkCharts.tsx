import { useId, useState, type ReactNode } from "react";
import { ArrowLeft, ArrowRight } from "lucide-react";
import { bilingual } from "../../i18n";
import type { StationLinkHistory, StationLinkPoint } from "./linkHistory";
import { StationLinkTracks } from "./StationLinkTracks";
import { stationDisplayDirection } from "./linkMetrics";
import { formatByteRate, formatRttMs, linkWords, stationLinkStatuses } from "./linkText";
import type { StationLinkRow } from "./stationMap";

/** The first link with samples of both traffic and RTT, else with either, else the first. */
function bestSampledLink(links: StationLinkRow[], history?: StationLinkHistory) {
  const score = ({ edge }: StationLinkRow) => {
    const points = history?.get(edge.id)?.points ?? [];
    if (points.some((p) => p.traffic !== undefined && p.maxRttMs !== undefined)) return 2;
    return points.some((p) => p.traffic !== undefined || p.maxRttMs !== undefined) ? 1 : 0;
  };
  return links.reduce<StationLinkRow | undefined>(
    (best, link) => (!best || score(link) > score(best) ? link : best),
    undefined,
  );
}

function LinkReadout({
  sites: [first, second],
  reading,
  zh,
}: {
  sites: StationLinkRow["sites"];
  reading?: StationLinkPoint;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const maximum = Math.max(reading?.outbound ?? 0, reading?.inbound ?? 0);
  const directions = [
    { key: "outbound", from: first, to: second, Arrow: ArrowRight },
    { key: "inbound", from: second, to: first, Arrow: ArrowLeft },
  ] as const;
  return (
    <div
      className="station-link-readout"
      aria-label={t("链路流量与时延", "Link traffic and latency")}
    >
      <div className="station-flow-readout">
        {directions.map(({ key, from, to, Arrow }) => {
          const rate = reading?.[key];
          return (
            <div className="station-flow-row" key={key} data-direction={key}>
              <div className="station-flow-names">
                <span>{t(...linkWords[key])}</span>
                <strong>
                  {from}
                  <ArrowRight size={13} aria-hidden="true" />
                  {to}
                </strong>
              </div>
              <strong className="station-flow-value">
                {rate === undefined ? t(...linkWords.noSample) : formatByteRate(rate, zh)}
              </strong>
              <div
                className="station-flow-track"
                data-missing={rate === undefined}
                aria-hidden="true"
              >
                {rate !== undefined && (
                  <i style={{ width: `${maximum > 0 ? (100 * rate) / maximum : 0}%` }} />
                )}
                <Arrow size={13} />
              </div>
            </div>
          );
        })}
      </div>
      <div className="station-latency-readout">
        <span>{t("最高 HTTP RTT", "Highest HTTP RTT")}</span>
        <strong>
          {reading?.maxRttMs === undefined
            ? t(...linkWords.noSample)
            : formatRttMs(reading.maxRttMs, zh)}
        </strong>
        <small>{t("丢包率未采集", "Packet loss not measured")}</small>
      </div>
    </div>
  );
}

function LinkControls({
  links,
  linkID,
  samples,
  pickedTime,
  clock,
  zh,
  onSelect,
  onPickTime,
}: {
  links: StationLinkRow[];
  linkID: string;
  samples: StationLinkPoint[];
  pickedTime: string;
  clock: Intl.DateTimeFormat;
  zh: boolean;
  onSelect: (linkID: string) => void;
  onPickTime: (time: string) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="station-link-chart-controls">
      <select
        aria-label={t("选择链路", "Select link")}
        value={linkID}
        onChange={(event) => onSelect(event.target.value)}
      >
        {links.map((link) => (
          <option key={link.edge.id} value={link.edge.id}>
            {link.label}
          </option>
        ))}
      </select>
      {samples.length > 1 && (
        <select
          aria-label={t("选择链路采样时间", "Select link sample time")}
          value={pickedTime}
          onChange={(event) => onPickTime(event.target.value)}
        >
          <option value="">
            {t("最新", "Latest")} {clock.format(samples.at(-1)!.time)}
          </option>
          {samples.map(({ time }) => (
            <option key={time} value={time}>
              {clock.format(time)}
            </option>
          ))}
        </select>
      )}
    </div>
  );
}

export function StationLinkTrends({
  links,
  selected,
  onSelect,
  history,
  now,
  zh,
  children,
}: {
  links: StationLinkRow[];
  selected?: string;
  onSelect: (linkID: string) => void;
  history?: StationLinkHistory;
  now: number;
  zh: boolean;
  children?: ReactNode;
}) {
  const t = bilingual(zh);
  const id = useId();
  const [selection, setSelection] = useState({ link: "", time: "" });
  const active =
    links.find(({ edge }) => edge.id === selected) ?? bestSampledLink(links, history);
  if (!active) return null;
  const { edge, reversed, sites } = active;
  const samples = (history?.get(edge.id)?.points ?? []).map((point) =>
    stationDisplayDirection(point, reversed),
  );
  const picked =
    selection.link === edge.id
      ? samples.find((point) => String(point.time) === selection.time)
      : undefined;
  const reading = picked ?? samples.at(-1);
  const clock = new Intl.DateTimeFormat(zh ? "zh-CN" : "en-GB", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
  return (
    <section className="station-link-diagnosis" aria-labelledby={id}>
      <header className="station-link-chart-head">
        <div>
          <h3 id={id}>{t("链路诊断", "Link diagnostics")}</h3>
          <span className="station-link-state" data-tone={edge.tone}>
            {t(...stationLinkStatuses[edge.tone])}
          </span>
        </div>
        <LinkControls
          links={links}
          linkID={edge.id}
          samples={samples}
          pickedTime={picked ? selection.time : ""}
          clock={clock}
          zh={zh}
          onSelect={onSelect}
          onPickTime={(time) => setSelection({ link: edge.id, time })}
        />
      </header>
      <LinkReadout sites={sites} reading={reading} zh={zh} />
      {children}
      <StationLinkTracks samples={samples} now={now} reading={reading} zh={zh} clock={clock} />
    </section>
  );
}

export function StationLinkHealth({
  links,
  zh,
}: {
  links: StationLinkRow[];
  zh: boolean;
}) {
  const t = bilingual(zh);
  const id = useId();
  if (!links.length) return null;
  const counts = Object.entries(stationLinkStatuses).map(([tone, status]) => ({
    tone,
    label: t(...status),
    count: links.filter(({ edge }) => edge.tone === tone).length,
  }));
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
      <h3 id={id}>{t("链路状态分布", "Link status breakdown")}</h3>
      <div className="station-link-health-body">
        <div
          className="station-link-donut"
          style={{ background: `conic-gradient(${slices.join(",")})` }}
        >
          <div>
            <strong>{links.length}</strong>
            <small>{t("链路组", "Link groups")}</small>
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
