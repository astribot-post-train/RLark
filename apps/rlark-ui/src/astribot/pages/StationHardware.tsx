import { useEffect, useMemo, useState } from "react";
import { Cpu, HardDrive, MemoryStick, Thermometer } from "lucide-react";
import { ApiError } from "../../api";
import {
  readHost,
  readTrend,
  type HostHistory,
  type HostMetric,
  type HostSummary,
  type StationItem,
} from "../api";
import { bilingual } from "../i18n";
import "./StationHardware.css";

const metrics = [
  ["cpu", "CPU 占用", "CPU usage", Cpu, "#3679ea"],
  ["temperature", "CPU 温度", "CPU temperature", Thermometer, "#de7620"],
  ["memory", "内存", "Memory", MemoryStick, "#8861dd"],
  ["systemDisk", "系统盘", "System disk", HardDrive, "#0d9d8c"],
] as const;

function format(value: number | null | undefined, metric: HostMetric) {
  return value == null
    ? "—"
    : value.toFixed(1) + (metric === "temperature" ? "°C" : "%");
}

function Trend({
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
  const [point, setPoint] = useState<number>();
  const { values, start, step } = series;
  const last = values.length - 1;
  const top =
    metric === "temperature"
      ? Math.max(100, ...values.map((v) => Math.ceil((v ?? 0) / 20) * 20))
      : 100;
  const time = (i: number) =>
    new Date((start + step * i) * 1000).toLocaleTimeString(
      zh ? "zh-CN" : "en-GB",
      {
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      },
    );
  if (last < 1 || !values.some((v) => v !== null))
    return <p>{zh ? "此时段暂无样本" : "No samples in this period"}</p>;
  const x = (i: number) => (1000 * i) / last;
  const y = (v: number) => 180 * (1 - v / top);
  const path = values
    .map((v, i) =>
      v == null ? "" : `${values[i - 1] == null ? "M" : "L"}${x(i)},${y(v)}`,
    )
    .join(" ");
  const index = Math.min(point ?? last, last);
  return (
    <div className="host-plot">
      <div className="host-scale">
        {[4, 3, 2, 1, 0].map((i) => (
          <span key={i}>
            {(top * i) / 4}
            {metric === "temperature" ? "°" : "%"}
          </span>
        ))}
      </div>
      <div>
        <output>
          {time(index)} · {format(values[index], metric)}
        </output>
        <svg
          viewBox="0 0 1000 180"
          preserveAspectRatio="none"
          role="img"
          aria-label={zh ? "历史趋势" : "Historical trend"}
        >
          {[0, 45, 90, 135, 180].map((h) => (
            <path
              key={h}
              d={`M0 ${h} H1000`}
              stroke="var(--line)"
              strokeDasharray="4 4"
            />
          ))}
          <path
            d={path}
            fill="none"
            stroke={color}
            strokeWidth="2"
            vectorEffect="non-scaling-stroke"
          />
          {values.map((v, i) =>
            v != null && values[i - 1] == null && values[i + 1] == null ? (
              <circle key={i} cx={x(i)} cy={y(v)} r="3" fill={color} />
            ) : null,
          )}
          <path d={`M${x(index)} 0 V180`} stroke={color} opacity=".55" />
        </svg>
        <input
          type="range"
          aria-label={zh ? "查看时间点" : "Inspect time"}
          aria-valuetext={time(index) + " " + format(values[index], metric)}
          min={0}
          max={last}
          value={index}
          onChange={(e) => setPoint(Number(e.target.value))}
          onPointerMove={(e) => {
            const bounds = e.currentTarget.getBoundingClientRect();
            setPoint(
              Math.max(
                0,
                Math.round((last * (e.clientX - bounds.left)) / bounds.width),
              ),
            );
          }}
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

export function StationHardware({
  station,
  zh,
}: {
  station: StationItem;
  zh: boolean;
}) {
  const { name, namespace } = station.metadata;
  const uid = station.spec.nodeUID;
  const t = useMemo(() => bilingual(zh), [zh]);
  const [metric, setMetric] = useState<HostMetric>("cpu");
  const [hours, setHours] = useState(24);
  const [host, setHost] = useState<HostSummary>();
  const [history, setHistory] = useState<HostHistory>();
  const [liveError, setLiveError] = useState("");
  const [trendError, setTrendError] = useState("");
  const selected = metrics.find((item) => item[0] === metric)!;

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number;
    async function refresh() {
      try {
        const current = (await readHost(name, namespace, signal)).nodes[name];
        if (signal.aborted) return;
        const valid = current?.member_uid === uid;
        setHost(valid ? current : undefined);
        setLiveError(valid ? "" : t("暂无实时样本", "No live sample"));
      } catch (error) {
        if (signal.aborted) return;
        setHost(undefined);
        setLiveError(
          error instanceof ApiError && error.status === 403
            ? t("无监控读取权限", "Monitoring access denied")
            : t("实时读数暂不可用", "Live readings unavailable"),
        );
      }
      timer = window.setTimeout(refresh, 15000);
    }
    void refresh();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [name, namespace, uid, t]);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number;
    setHistory(undefined);
    setTrendError("");
    async function refresh() {
      try {
        const data = await readTrend(name, namespace, metric, hours, signal);
        if (signal.aborted) return;
        if (data.member_uid !== uid) throw new Error("Node changed");
        setHistory(data);
        setTrendError("");
      } catch (error) {
        if (signal.aborted) return;
        setHistory(undefined);
        setTrendError(
          error instanceof ApiError && error.status === 403
            ? t("无历史读取权限", "History access denied")
            : t("趋势暂不可用", "Trend unavailable"),
        );
      }
      timer = window.setTimeout(
        refresh,
        hours === 24 ? 300000 : hours === 6 ? 60000 : 15000,
      );
    }
    void refresh();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [name, namespace, uid, metric, hours, t]);

  const cores = Object.entries(host?.cores ?? {});
  return (
    <div className="station-host">
      <div className="host-metrics">
        {metrics.map(([id, cn, en, Icon, color]) => (
          <button
            type="button"
            key={id}
            aria-pressed={metric === id}
            onClick={() => setMetric(id)}
          >
            <Icon color={color} size={24} />
            <span>
              {t(cn, en)}
              <strong>{format(host?.[id], id)}</strong>
            </span>
          </button>
        ))}
      </div>
      <div className="host-row">
        <strong>{t(selected[1] + "趋势", selected[2] + " trend")}</strong>
        <div>
          {[1, 6, 24].map((h) => (
            <button
              type="button"
              key={h}
              aria-pressed={h === hours}
              onClick={() => setHours(h)}
            >
              {h}
              {t(" 小时", " h")}
            </button>
          ))}
        </div>
      </div>
      {history ? (
        <Trend
          key={metric + hours}
          series={history}
          metric={metric}
          color={selected[4]}
          zh={zh}
        />
      ) : (
        <p role="status">{trendError || t("正在读取趋势…", "Loading…")}</p>
      )}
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
      {!cores.length && (
        <p>{liveError || t("暂无逐核数据", "No per-CPU data")}</p>
      )}
      <footer>
        Prometheus · {t("15 秒刷新", "15 s refresh")}{" "}
        {host && (
          <>
            · {t("采样时间", "Sampled at")}{" "}
            {new Date(host.observed_at * 1000).toLocaleTimeString()}
            {Date.now() / 1000 - host.observed_at > 45 &&
              t("（已过期）", " (stale)")}
          </>
        )}
      </footer>
    </div>
  );
}
