import { useCallback, useEffect, useState } from "react";
import { Cpu, HardDrive, MemoryStick, Thermometer } from "lucide-react";
import { ApiError } from "../../api";
import { readHost, readTrend, type HostMetric, type HostSummary, type StationItem } from "../api";
import { bilingual } from "../i18n";
import { formatMetric, StationHardwareTrend } from "./StationHardwareTrend";
import "./StationHardware.css";

const metrics = [
  { id: "cpu", zh: "CPU 占用", en: "CPU usage", Icon: Cpu, color: "#3679ea" },
  { id: "temperature", zh: "CPU 温度", en: "CPU temperature", Icon: Thermometer, color: "#de7620" },
  { id: "memory", zh: "内存", en: "Memory", Icon: MemoryStick, color: "#8861dd" },
  { id: "systemDisk", zh: "系统盘", en: "System disk", Icon: HardDrive, color: "#0d9d8c" },
] as const;

const periods = [
  { hours: 1, refreshMs: 15_000 },
  { hours: 6, refreshMs: 60_000 },
  { hours: 24, refreshMs: 300_000 },
] as const;

const LIVE_REFRESH_MS = 15_000;
const STALE_AFTER_SECONDS = 45;

interface Reading<T> {
  data?: T;
  failure?: "denied" | "unavailable";
}

// Reads at once and again refreshMs after each answer, or LIVE_REFRESH_MS after a failure. Another read function starts over from nothing.
function useRepeatedRead<T>(read: (signal: AbortSignal) => Promise<T>, refreshMs: number) {
  const [reading, setReading] = useState<Reading<T>>({});
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number;
    setReading({});
    async function refresh() {
      let next: Reading<T>;
      try {
        next = { data: await read(signal) };
      } catch (error) {
        const denied = error instanceof ApiError && error.status === 403;
        next = { failure: denied ? "denied" : "unavailable" };
      }
      if (signal.aborted) return;
      setReading(next);
      timer = window.setTimeout(refresh, next.failure ? LIVE_REFRESH_MS : refreshMs);
    }
    void refresh();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [read, refreshMs]);
  return reading;
}

function LogicalCores({ live, zh }: { live: Reading<HostSummary | null>; zh: boolean }) {
  const t = bilingual(zh);
  const cores = Object.entries(live.data?.cores ?? {});
  let missing = t("暂无逐核数据", "No per-CPU data");
  if (live.failure === "denied") missing = t("无监控读取权限", "Monitoring access denied");
  if (live.failure === "unavailable") missing = t("实时读数暂不可用", "Live readings unavailable");
  if (live.data === null) missing = t("暂无实时样本", "No live sample");
  return (
    <>
      <div className="host-row">
        <strong>{t("逻辑 CPU 占用", "Logical CPUs")}</strong>
        {t("近 1 分钟均值", "1-minute average")}
      </div>
      <div className="host-cores">
        {cores.map(([id, value]) => (
          <div key={id}>
            <span>CPU {id}</span>
            <b>{Math.round(value)}%</b>
            <progress max="100" value={value} aria-label={"CPU " + id} />
          </div>
        ))}
      </div>
      {!cores.length && <p>{missing}</p>}
    </>
  );
}

function MetricTrend({
  station,
  metric,
  zh,
}: {
  station: StationItem;
  metric: (typeof metrics)[number];
  zh: boolean;
}) {
  const t = bilingual(zh);
  const { name, namespace } = station.metadata;
  const uid = station.spec.nodeUID;
  const [period, setPeriod] = useState<(typeof periods)[number]>(periods[2]);
  const { hours, refreshMs } = period;
  const readHistory = useCallback(
    async (signal: AbortSignal) => {
      const history = await readTrend(name, namespace, metric.id, hours, signal);
      if (history.member_uid !== uid) throw new Error("Node changed");
      return history;
    },
    [name, namespace, uid, metric.id, hours],
  );
  const { data: history, failure } = useRepeatedRead(readHistory, refreshMs);

  let status = t("正在读取趋势…", "Loading…");
  if (failure === "denied") status = t("无历史读取权限", "History access denied");
  if (failure === "unavailable") status = t("趋势暂不可用", "Trend unavailable");
  return (
    <>
      <div className="host-row">
        <strong>{t(`${metric.zh}趋势`, `${metric.en} trend`)}</strong>
        <div>
          {periods.map((choice) => (
            <button
              type="button"
              key={choice.hours}
              aria-pressed={choice === period}
              onClick={() => setPeriod(choice)}
            >
              {choice.hours}
              {t(" 小时", " h")}
            </button>
          ))}
        </div>
      </div>
      {history ? (
        <StationHardwareTrend
          key={metric.id + hours}
          series={history}
          metric={metric.id}
          color={metric.color}
          zh={zh}
        />
      ) : (
        <p role="status">{status}</p>
      )}
    </>
  );
}

export function StationHardware({ station, zh }: { station: StationItem; zh: boolean }) {
  const t = bilingual(zh);
  const { name, namespace } = station.metadata;
  const uid = station.spec.nodeUID;
  const [metricID, setMetricID] = useState<HostMetric>("cpu");
  const metric = metrics.find((item) => item.id === metricID)!;
  // null: the answer holds no sample of this very Node.
  const readLive = useCallback(
    async (signal: AbortSignal) => {
      const current = (await readHost(name, namespace, signal)).nodes[name];
      return current?.member_uid === uid ? current : null;
    },
    [name, namespace, uid],
  );
  const live = useRepeatedRead(readLive, LIVE_REFRESH_MS);
  const host = live.data;

  return (
    <div className="station-host">
      <div className="host-metrics">
        {metrics.map(({ id, zh: labelZH, en, Icon, color }) => (
          <button
            type="button"
            key={id}
            aria-pressed={metricID === id}
            onClick={() => setMetricID(id)}
          >
            <Icon color={color} size={24} />
            <span>
              {t(labelZH, en)}
              <strong>{formatMetric(host?.[id], id)}</strong>
            </span>
          </button>
        ))}
      </div>
      <MetricTrend station={station} metric={metric} zh={zh} />
      <LogicalCores live={live} zh={zh} />
      <footer>
        Prometheus · {t("15 秒刷新", "15 s refresh")}{" "}
        {host && (
          <>
            · {t("采样时间", "Sampled at")}{" "}
            {new Date(host.observed_at * 1000).toLocaleTimeString()}
            {Date.now() / 1000 - host.observed_at > STALE_AFTER_SECONDS &&
              t("（已过期）", " (stale)")}
          </>
        )}
      </footer>
    </div>
  );
}
