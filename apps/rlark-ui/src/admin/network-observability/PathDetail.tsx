import { useState } from "react";
import type {
  NetworkPathSummary,
  NetworkPathSamplesResponse,
  NetworkSampleRangeSeconds,
} from "../../api";
import type { Lang } from "../../i18n";
import {
  classifyPathStatus,
  describeSourceState,
  formatAge,
  formatDirectionalRate,
  formatNoReplyRate,
  formatRttMs,
  formatUtcClock,
  formatWindowRange,
  type NetworkTrendMetric,
  type OverlayLayers,
} from "../../utils/networkObservability";
import { TrendChart } from "./TrendChart";
import { formatTransport } from "./formatTransport";

interface PathDetailProps {
  lang: Lang;
  selectedPath: NetworkPathSummary | null;
  samples: NetworkPathSamplesResponse | null;
  overlays: OverlayLayers;
  serverTime?: string;
  rangeSeconds: NetworkSampleRangeSeconds;
  onRange: (range: NetworkSampleRangeSeconds) => void;
}

function formatOnline(online: boolean | null, zh: boolean): string {
  if (online === true) return zh ? "在线" : "Online";
  if (online === false) return zh ? "离线" : "Offline";
  return zh ? "未知" : "Unknown";
}

export function PathDetail({
  lang,
  selectedPath,
  samples,
  overlays,
  serverTime,
  rangeSeconds,
  onRange,
}: PathDetailProps) {
  const zh = lang === "zh";
  const [trendMetric, setTrendMetric] = useState<NetworkTrendMetric>("rtt");
  return (
    <section
      className="netobs-panel netobs-detail"
      aria-labelledby="netobs-detail-heading"
    >
      <div className="netobs-panel-head">
        <div>
          <h2 id="netobs-detail-heading">
            {selectedPath
              ? `${selectedPath.source.name} → ${selectedPath.destination.name}`
              : zh
                ? "选择一条路径查看详情与趋势"
                : "Select a path for details & trends"}
          </h2>
          {selectedPath && (
            <p className="netobs-detail-meta">
              {formatTransport(selectedPath.transport, zh)} ·{" "}
              {zh ? "源节点" : "Source"}:{" "}
              {formatOnline(selectedPath.health.sourceOnline, zh)} ·{" "}
              {zh ? "目的节点" : "Destination"}:{" "}
              {formatOnline(selectedPath.health.destinationOnline, zh)}
              {selectedPath.health.reason
                ? ` · ${selectedPath.health.reason}`
                : ""}
            </p>
          )}
        </div>
        <div className="netobs-table-filters">
          <select
            aria-label={zh ? "趋势指标" : "Trend metric"}
            value={trendMetric}
            onChange={(event) =>
              setTrendMetric(event.target.value as NetworkTrendMetric)
            }
          >
            <option value="rtt">RTT P95</option>
            <option value="loss">{zh ? "无应答率" : "No Reply Rate"}</option>
            <option value="up">{zh ? "业务上行" : "Business Up"}</option>
            <option value="down">{zh ? "业务下行" : "Business Down"}</option>
          </select>
          <select
            aria-label={zh ? "趋势时间范围" : "Trend range"}
            value={String(rangeSeconds)}
            onChange={(event) =>
              onRange(Number(event.target.value) as NetworkSampleRangeSeconds)
            }
          >
            <option value="300">{zh ? "近 5 分钟" : "Last 5 min"}</option>
            <option value="900">{zh ? "近 15 分钟" : "Last 15 min"}</option>
          </select>
        </div>
      </div>

      <TrendChart
        selectedPath={selectedPath}
        samples={samples}
        metric={trendMetric}
        zh={zh}
      />
      {selectedPath && (
        <div className="netobs-detail-grid">
          <div
            className={`netobs-source-card ${!overlays.diagnostic ? "netobs-tile-muted" : ""}`}
          >
            <div className="netobs-source-head">
              <h3>{zh ? "诊断探测（独立数据源）" : "Diagnostic Probe"}</h3>
              <span
                className={`netobs-chip netobs-chip-${describeSourceState(selectedPath.probe?.state, lang).tone}`}
              >
                {selectedPath.probeConfigured
                  ? describeSourceState(selectedPath.probe?.state, lang).label
                  : zh
                    ? "未配置"
                    : "Unconfigured"}
              </span>
            </div>
            <div className="netobs-kv-list">
              <div className="netobs-kv">
                <span>{zh ? "探测状态" : "Probe State"}</span>
                <b className="netobs-mono">
                  {classifyPathStatus(selectedPath, lang).label}
                </b>
              </div>
              <div className="netobs-kv">
                <span>RTT P50 / P95</span>
                <b className="netobs-mono">
                  {formatRttMs(selectedPath.probe?.rttP50Ms)} /{" "}
                  {formatRttMs(selectedPath.probe?.rttP95Ms)}
                </b>
              </div>
              <div className="netobs-kv">
                <span>{zh ? "建连 P50 / P95" : "Connect P50 / P95"}</span>
                <b className="netobs-mono">
                  {formatRttMs(selectedPath.probe?.connectP50Ms)} /{" "}
                  {formatRttMs(selectedPath.probe?.connectP95Ms)}
                </b>
              </div>
              <div className="netobs-kv">
                <span>{zh ? "无应答率" : "No Reply Rate"}</span>
                <b className="netobs-mono">
                  {formatNoReplyRate(selectedPath.probe, true)}
                </b>
              </div>
              <div className="netobs-kv">
                <span>{zh ? "采集窗口" : "Window"}</span>
                <b className="netobs-mono">
                  {formatWindowRange(selectedPath.probe)}
                </b>
              </div>
              <div className="netobs-kv">
                <span>{zh ? "最近更新" : "Last Updated"}</span>
                <b className="netobs-mono">
                  {formatUtcClock(selectedPath.probe?.lastUpdatedAt)} (
                  {formatAge(
                    selectedPath.probe?.lastUpdatedAt,
                    serverTime,
                    lang,
                  )}
                  )
                </b>
              </div>
            </div>
          </div>

          <div
            className={`netobs-source-card ${!overlays.business ? "netobs-tile-muted" : ""}`}
          >
            <div className="netobs-source-head">
              <h3>{zh ? "业务采集（独立数据源）" : "Business Forwarding"}</h3>
              <span
                className={`netobs-chip netobs-chip-${describeSourceState(selectedPath.business?.state, lang).tone}`}
              >
                {selectedPath.businessExpected
                  ? describeSourceState(selectedPath.business?.state, lang)
                      .label
                  : zh
                    ? "仅诊断"
                    : "Probe only"}
              </span>
            </div>
            <div className="netobs-kv-list">
              <div className="netobs-kv">
                <span>{zh ? "上行 / 下行" : "Up / Down"}</span>
                <b className="netobs-mono">
                  {formatDirectionalRate(selectedPath.business)}
                </b>
              </div>
              <div className="netobs-kv">
                <span>{zh ? "采集窗口" : "Window"}</span>
                <b className="netobs-mono">
                  {formatWindowRange(selectedPath.business)}
                </b>
              </div>
              <div className="netobs-kv">
                <span>{zh ? "最近更新" : "Last Updated"}</span>
                <b className="netobs-mono">
                  {formatUtcClock(selectedPath.business?.lastUpdatedAt)} (
                  {formatAge(
                    selectedPath.business?.lastUpdatedAt,
                    serverTime,
                    lang,
                  )}
                  )
                </b>
              </div>
              <div className="netobs-kv">
                <span>{zh ? "统计口径" : "Scope"}</span>
                <b>
                  {zh
                    ? "仅统计完整窗口内源侧转发应用字节，不含探针与控制流量"
                    : "Source-forwarded application bytes over complete windows only"}
                </b>
              </div>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
