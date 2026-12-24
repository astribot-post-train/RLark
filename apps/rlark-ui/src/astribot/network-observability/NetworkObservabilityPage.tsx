import { useEffect, useMemo, useState, type ReactNode } from "react";
import { nodesApi } from "../../backend";
import type { Lang } from "../../i18n";
import { bilingual } from "../i18n";
import { shouldShowRegistryFallback } from "../lib/networkObservability";
import { StationTelemetry } from "../pages/network-observability/StationTelemetry";
import { PageHeader } from "./PageHeader";
import { PodMetrics } from "./PodMetrics";
import { derivePodMetricsView } from "./podMetricsView";
import { useNetworkObservability } from "./useNetworkObservability";

function useRegistryNodeName(enabled: boolean, uid: string): string {
  const [resolved, setResolved] = useState<{ uid: string; name: string }>();
  useEffect(() => {
    if (!enabled || !uid) return;
    let current = true;
    void nodesApi.list().then((records) => {
      const name = records.find((node) => node.metadata.uid === uid)?.metadata.name;
      if (current && name) setResolved({ uid, name });
    }).catch(() => undefined);
    return () => { current = false; };
  }, [enabled, uid]);
  return resolved?.uid === uid ? resolved.name : uid;
}

function PodPathUnavailableView({
  zh, paused, cluster, node, backToGlobal, onRetry,
}: {
  zh: boolean; paused: boolean; cluster: string; node: string; backToGlobal: ReactNode; onRetry: () => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="page-content resource-page network-observability-page">
      <header className="netobs-head">
        <div className="netobs-title-group"><h1>{t("网络观测", "Network Observability")}</h1></div>
      </header>
      <StationTelemetry zh={zh} paused={paused} cluster={cluster} node={node} />
      <section className="netobs-scope-bar" aria-label={t("Pod 路径指标", "Pod Path Metrics")}>
        <span role="status">{t("Pod 路径指标接口未启用", "The Pod path metrics API is disabled")}</span>
        <div className="netobs-scope-controls">
          {backToGlobal}
          <button type="button" className="netobs-btn" onClick={onRetry}>{t("重试路径指标", "Retry path metrics")}</button>
        </div>
      </section>
    </div>
  );
}

export function NetworkObservabilityPage({ lang }: { lang: Lang }) {
  const zh = lang === "zh";
  const t = bilingual(zh);
  const [searchText, setSearchText] = useState("");
  const [showEmptyPodMetrics, setShowEmptyPodMetrics] = useState(false);
  const network = useNetworkObservability();
  const { controller, state, syncScope } = network;
  const podPathUnavailable = shouldShowRegistryFallback({ disabled: state.disabled, errorStatus: state.error?.status ?? null });
  const fallbackNode = useRegistryNodeName(podPathUnavailable, state.scope.node);
  const view = useMemo(() => derivePodMetricsView(state, searchText), [state, searchText]);
  const showPodMetrics = view.hasPodMetrics || showEmptyPodMetrics;

  const backToGlobal = (state.scope.cluster || state.scope.node) && (
    <button type="button" className="netobs-btn" onClick={() => syncScope({ cluster: "", node: "" })}>
      {t("返回全局", "Back to Global")}
    </button>
  );

  if (podPathUnavailable) {
    return (
      <PodPathUnavailableView
        zh={zh} paused={state.hidden} cluster={state.scope.cluster} node={fallbackNode}
        backToGlobal={backToGlobal} onRetry={() => void controller.retryAfterDisabled()}
      />
    );
  }

  return (
    <div className="page-content resource-page network-observability-page">
      <PageHeader state={state} lang={lang} onPause={() => controller.setPaused(!state.paused)} onRefresh={() => void controller.refreshNow()} />
      <StationTelemetry zh={zh} paused={state.paused || state.hidden} cluster={state.scope.cluster} node={view.selectedNodeLabel} />
      {!view.hasPodMetrics && (
        <button
          type="button" className="netobs-panel station-pod-unconfigured" aria-expanded={showPodMetrics}
          onClick={() => setShowEmptyPodMetrics((open) => !open)}
        >
          <strong>{t("Pod 路径指标", "Pod path metrics")}</strong>
          <span>
            {state.overview
              ? t("尚未配置 Pod 路径探测或业务采集", "Pod probes and business collection are unconfigured")
              : t("暂无 Pod 路径快照", "No Pod path snapshot")}
          </span>
        </button>
      )}
      {showPodMetrics && (
        <PodMetrics
          lang={lang} network={network} view={view} searchText={searchText} onSearch={setSearchText} backToGlobal={backToGlobal}
        />
      )}
    </div>
  );
}
