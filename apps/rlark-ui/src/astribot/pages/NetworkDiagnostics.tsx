import { Activity, ChevronDown } from "lucide-react";
import type { SiteNetworkMember, SiteNetworkSite, SiteNetworkView } from "../siteNetworkApi";
import { DisclosureSummary } from "../components/DisclosureSummary";
import { PublicRelays } from "../components/PublicRelays";
import { bilingual } from "../i18n";
import { ScanActivityPanel } from "./ScanActivityPanel";
import { SiteContextPanel } from "./SiteContextPanel";
import type { useSiteInsights } from "./useSiteInsights";

export function NetworkDiagnostics({
  data,
  selectedSite,
  selectedSiteData,
  siteHubs,
  clusterTitle,
  generationPending,
  readOnly,
  contextOpen,
  insights,
  zh,
  onToggleContext,
  onSelectSite,
  onRefresh,
  onNavigateStations,
}: {
  data: SiteNetworkView;
  selectedSite: string;
  selectedSiteData?: SiteNetworkSite;
  siteHubs: SiteNetworkMember[];
  clusterTitle: (id: string) => string;
  generationPending: boolean;
  readOnly: boolean;
  contextOpen: boolean;
  insights: ReturnType<typeof useSiteInsights>;
  zh: boolean;
  onToggleContext: (open: boolean) => void;
  onSelectSite: (site: string) => void;
  onRefresh: () => void;
  onNavigateStations: () => void;
}) {
  const t = bilingual(zh);
  return (
    <details className="site-network-diagnostics astribot-panel-card astribot-disclosure">
      <summary className="site-network-diagnostics-summary">
        <span className="site-network-diagnostics-title">
          <Activity size={16} aria-hidden="true" />
          {t("网络状态与诊断", "Network status and diagnostics")}
        </span>
        <NetworkHealth data={data} generationPending={generationPending} zh={zh} />
        <ChevronDown className="astribot-disclosure-chevron" size={16} aria-hidden="true" />
      </summary>
      <div className="site-network-diagnostic-body">
        <PublicRelays zh={zh} disabled={readOnly} />
        <SiteContextPanel
          site={selectedSiteData}
          hubs={siteHubs}
          nodeClasses={data.nodeClasses}
          clusterTitle={clusterTitle}
          open={contextOpen}
          zh={zh}
          onToggle={onToggleContext}
        />
        <ScanRules zh={zh} />
        <ScanActivityPanel
          sites={data.sites}
          insights={insights}
          selectedSite={selectedSite}
          zh={zh}
          onSelectSite={onSelectSite}
          onRefresh={onRefresh}
          onNavigateStations={onNavigateStations}
        />
      </div>
    </details>
  );
}

function HealthItem({ tone, title, label, value }: { tone: string; title: string; label: string; value: string }) {
  return (
    <span className={`site-network-health-item ${tone}`} title={title}>
      <i />
      <span><small>{label}</small><strong>{value}</strong></span>
    </span>
  );
}

// One condition of the site network, in words; its reason and message are on hover.
function ConditionHealth({
  data,
  type,
  label,
  okText,
  badText,
  badTone,
  zh,
}: {
  data: SiteNetworkView;
  type: "Ready" | "FullyConnected";
  label: string;
  okText: string;
  badText: string;
  badTone: "is-bad" | "is-warn";
  zh: boolean;
}) {
  const condition = data.status.conditions?.find((item) => item.type === type);
  const unknown = { tone: "is-idle", value: bilingual(zh)("未知", "Unknown") };
  if (!condition) return <HealthItem {...unknown} label={label} title={`${type} · ${unknown.value}`} />;
  const { status, reason, message } = condition;
  const views: Record<string, typeof unknown> = {
    True: { tone: "is-ok", value: okText },
    False: { tone: badTone, value: badText },
  };
  const title = [type, status, reason].filter(Boolean).join(" · ") + (message ? ` — ${message}` : "");
  return <HealthItem {...(views[status] ?? unknown)} label={label} title={title} />;
}

function NetworkHealth({
  data,
  generationPending,
  zh,
}: {
  data: SiteNetworkView;
  generationPending: boolean;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const generation = `${data.status.observedGeneration ?? "—"} / ${data.generation}`;
  return (
    <div className="site-network-health" aria-label={t("站点网络健康", "Site network health")}>
      <ConditionHealth
        data={data}
        type="Ready"
        label={t("网络就绪", "Ready")}
        okText={t("就绪", "Ready")}
        badText={t("未就绪", "Not ready")}
        badTone="is-bad"
        zh={zh}
      />
      <ConditionHealth
        data={data}
        type="FullyConnected"
        label={t("全部互通", "Connected")}
        okText={t("全部可达", "All reachable")}
        badText={t("存在不可达", "Unreachable paths")}
        badTone="is-warn"
        zh={zh}
      />
      <HealthItem
        tone={generationPending ? "is-warn" : "is-ok"}
        title={`${t("配置版本", "Generation")} · ${generation}`}
        label={t("配置版本", "Generation")}
        value={generation}
      />
    </div>
  );
}

function ScanRules({ zh }: { zh: boolean }) {
  const t = bilingual(zh);
  return (
    <details className="site-network-rules-panel astribot-disclosure">
      <DisclosureSummary title={t("扫描范围与限制", "Scanning scope and limits")}>
        <span className="site-network-rules-meta">
          {t("5 条 · 所有站点共用", "5 rules · shared by all sites")}
        </span>
      </DisclosureSummary>
      <ul className="site-network-rules">
        <li>
          {t(
            "自动识别依赖 NodeClass.spec.discovery.hostKeyFingerprints。未匹配的 SSH 设备只能作为未分类候选出现。",
            "Automatic classification relies on NodeClass.spec.discovery.hostKeyFingerprints. Unmatched SSH devices can appear as unclassified candidates.",
          )}
        </li>
        <li>
          {t(
            "Hub 直连的私网也会扫描；大于 /22 的网段只扫描 Hub 所在的 /22。",
            "Hub-connected private networks are scanned too. For networks wider than /22, only the Hub's /22 is scanned.",
          )}
        </li>
        <li>
          {t("多个站点网段重叠时可能出现重复 Machine。", "Overlapping site ranges may produce duplicate Machine records.")}
        </li>
        <li>
          {t(
            "设置约 30 秒生效；已有 Machine 不会自动删除。",
            "Changes take effect in about 30 seconds. Existing Machines are not deleted automatically.",
          )}
        </li>
        <li>{t("没有已入网 Hub 的站点不会扫描。", "A site without an enrolled Hub will not scan.")}</li>
      </ul>
    </details>
  );
}
