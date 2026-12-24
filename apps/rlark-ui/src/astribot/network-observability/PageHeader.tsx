import { Activity, AlertTriangle, Pause, Play, RefreshCw, RotateCcw } from "lucide-react";
import type { Lang } from "../../i18n";
import { bilingual } from "../i18n";
import type { NetworkObservabilityError, NetworkObservabilityState } from "../lib/networkController.js";
import { formatUtcClock, type NetworkTone } from "../lib/networkObservability";

type Translate = ReturnType<typeof bilingual>;

function pollingStatus(
  { error, paused, hidden, refreshing }: NetworkObservabilityState,
  t: Translate,
): { tone: NetworkTone; text: string } {
  const stopped = error ? "bad" : "muted";
  const running = error ? "bad" : "good";
  if (hidden) return { tone: stopped, text: t("页面隐藏 · 轮询已暂停", "Tab hidden · Polling paused") };
  if (paused) return { tone: stopped, text: t("已暂停自动刷新", "Auto-refresh paused") };
  if (refreshing) return { tone: running, text: t("正在刷新快照…", "Refreshing snapshot…") };
  return { tone: running, text: t("实时数据 · 每 5 秒串行刷新", "Live · 5s serial refresh") };
}

function ErrorBanner({ error, keepsSnapshot, t, onRetry }: {
  error: NetworkObservabilityError;
  keepsSnapshot: boolean;
  t: Translate;
  onRetry: () => void;
}) {
  const titles = {
    unavailable: t("观测依赖暂时不可用 (HTTP 503)", "Telemetry dependency unavailable (HTTP 503)"),
    stale_snapshot: t("快照已过期 (HTTP 409)", "Snapshot expired (HTTP 409)"),
    error: t("网络观测数据拉取失败", "Failed to load network observability data"),
  };
  return (
    <div className="netobs-error-banner" role="alert">
      <div className="netobs-error-main">
        <AlertTriangle size={16} />
        <div>
          <strong>{titles[error.kind]}</strong>
          <p>
            {error.message}
            {keepsSnapshot && t(" · 当前保留最后一次有效快照。", " · Retaining last good snapshot.")}
          </p>
        </div>
      </div>
      <button type="button" className="netobs-btn netobs-btn-primary" onClick={onRetry}>
        <RotateCcw size={14} />
        <span>{t("重试", "Retry")}</span>
      </button>
    </div>
  );
}

// The title, whether polling is live, paused or failing, the snapshot it shows, and the error banner.
export function PageHeader({ state, lang, onPause, onRefresh }: {
  state: NetworkObservabilityState;
  lang: Lang;
  onPause: () => void;
  onRefresh: () => void;
}) {
  const t = bilingual(lang === "zh");
  const { overview, error, paused, staleRefresh } = state;
  const status = pollingStatus(state, t);
  return (
    <>
      <header className="netobs-head">
        <div className="netobs-title-group">
          <div className="netobs-eyebrow">
            <Activity size={14} />
            <span>{t("集群管理 · 实时观测", "Clusters · Live Telemetry")}</span>
          </div>
          <h1>{t("网络观测", "Network Observability")}</h1>
        </div>
        <div className="netobs-status-bar">
          <span className={`netobs-dot netobs-dot-${status.tone}`} />
          <span className="netobs-status-text">{status.text}</span>
          {overview?.snapshotId && (
            <span className="netobs-pill netobs-mono" title={overview.snapshotId}>
              {t("快照", "Snapshot")} {formatUtcClock(overview.serverTime)}
            </span>
          )}
          {staleRefresh.count > 0 && (
            <span className="netobs-pill netobs-pill-warn">
              {`${t("已自动刷新过期快照", "Stale snapshot refreshed")} (${staleRefresh.count})`}
            </span>
          )}
          <button type="button" className="netobs-btn" onClick={onPause}>
            {paused ? <Play size={14} /> : <Pause size={14} />}
            <span>{paused ? t("恢复", "Resume") : t("暂停", "Pause")}</span>
          </button>
          <button type="button" className="netobs-btn" onClick={onRefresh} disabled={state.loading}>
            <RefreshCw size={14} className={state.refreshing ? "netobs-spin" : ""} />
            <span>{t("立即刷新", "Refresh")}</span>
          </button>
        </div>
      </header>
      {error && <ErrorBanner error={error} keepsSnapshot={Boolean(overview)} t={t} onRetry={onRefresh} />}
    </>
  );
}
