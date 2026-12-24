import { useEffect, useMemo, useState, type ComponentProps } from "react";
import { AlertTriangle, Boxes, ChevronLeft, RefreshCw } from "lucide-react";
import { RefreshOverlay } from "../../components/shared";
import type { SiteNetworkView } from "../api";
import { bilingual } from "../i18n";
import { clusterTitle, siteDisplay, validateDiscovery } from "../lib/siteNetwork";
import { NetworkDiagnostics } from "./NetworkDiagnostics";
import { SiteDiscoveryEditor } from "./SiteDiscoveryEditor";
import { SiteTabs } from "./SiteTabs";
import { useSiteDrafts } from "./useSiteDrafts";
import { useSiteInsights } from "./useSiteInsights";
import "../styles/forms.css";
import "./SiteNetworkSettings.css";
import "./SiteDiscoveryEditor.css";
import "./NetworkDiagnostics.css";

type Navigate = (id: string, sub?: string) => void;
type SiteDrafts = ReturnType<typeof useSiteDrafts>;

// The spec has changes the SiteNetwork controller has not applied yet.
const isGenerationPending = (data: SiteNetworkView) => (data.status.observedGeneration ?? 0) < data.generation;

function PageHeader({ zh, navigate, refreshing, onRefresh }: {
  zh: boolean;
  navigate: Navigate;
  refreshing: boolean;
  onRefresh: () => void;
}) {
  const t = bilingual(zh);
  return (
    <header className="astribot-page-head site-network-page-head">
      <div className="site-network-head-copy">
        <h2>{t("站点扫描设置", "Discovery Settings")}</h2>
        <p>
          {t(
            "选择站点，设置手动扫描的范围和管理面拨号 Hub。",
            "Choose a site to configure its manual scan ranges and management dial-out Hub.",
          )}
        </p>
      </div>
      <div className="astribot-page-actions site-network-head-actions">
        <button type="button" className="secondary-button" onClick={() => navigate("stations", "models")}>
          <Boxes size={14} />
          {t("机器人型号", "Robot models")}
        </button>
        <button type="button" className="secondary-button" onClick={() => navigate("stations", "join")}>
          <ChevronLeft size={14} />
          {t("返回入网", "Back to joining")}
        </button>
        <button type="button" className="secondary-button" onClick={onRefresh} disabled={refreshing}>
          <RefreshCw size={14} />
          {t("刷新", "Refresh")}
        </button>
      </div>
    </header>
  );
}

function NetworkStatusBanner({ data, zh }: { data: SiteNetworkView; zh: boolean }) {
  const t = bilingual(zh);
  const generationPending = isGenerationPending(data);
  const unreachable = data.status.unreachable ?? [];
  if (!generationPending && unreachable.length === 0) return null;
  const generations = `${data.status.observedGeneration ?? "—"} / ${data.generation}`;
  return (
    <div className="site-network-inline-status" role="status">
      <AlertTriangle size={16} aria-hidden="true" />
      <span>
        {generationPending &&
          t(`等待应用配置（${generations}）。`, `Waiting for configuration to apply (${generations}).`)}{" "}
        {unreachable.length > 0 &&
          t(`不可达路径：${unreachable.join("、")}。`, `Unreachable paths: ${unreachable.join(", ")}.`)}
      </span>
    </div>
  );
}

function ErrorBanners({ network, zh }: { network: SiteDrafts; zh: boolean }) {
  const t = bilingual(zh);
  const { readOnly, loadError, actionError } = network;
  return (
    <>
      {readOnly && (
        <div className="site-network-inline-status" role="alert">
          {t("当前账号没有管理员权限，无法读取或保存扫描设置。", "This account cannot read or save discovery settings.")}
        </div>
      )}
      {loadError && (
        <div className="site-network-error" role="alert">
          {loadError}
          {!readOnly && (
            <button type="button" className="secondary-button" onClick={() => void network.load(false)}>
              {t("重试", "Retry")}
            </button>
          )}
        </div>
      )}
      {actionError && <div className="site-network-error" role="alert">{actionError}</div>}
    </>
  );
}

// The chosen site (the first until one is), the Hubs of the network and what was read of its sites.
function useChosenSite(data: SiteNetworkView, savedEvents: SiteDrafts["savedEvents"], zh: boolean) {
  const [chosenSite, selectSite] = useState("");
  const hubs = useMemo(() => data.members.filter((member) => member.role === "Hub"), [data]);
  const hubCounts = useMemo(
    () => new Map(data.sites.map(({ name }) => [name, hubs.filter((hub) => hub.site === name).length])),
    [data, hubs],
  );
  const insights = useSiteInsights(data, hubCounts, savedEvents, zh);
  const { loadInsights } = insights;
  useEffect(() => void loadInsights(data), [data, loadInsights]);
  const site = data.sites.find((item) => item.name === chosenSite) ?? data.sites[0];
  return { site, selectSite, hubs, hubCounts, insights };
}

type SharedPanelProps = Pick<
  ComponentProps<typeof SiteDiscoveryEditor>,
  "siteHubs" | "clusterTitle" | "generationPending" | "readOnly" | "zh"
>;

// The tabs of the sites and the editor of the chosen one.
function SiteBoard({ data, network, chosen, shared }: {
  data: SiteNetworkView;
  network: SiteDrafts;
  chosen: ReturnType<typeof useChosenSite>;
  shared: SharedPanelProps;
}) {
  const { site, selectSite, hubs, hubCounts, insights } = chosen;
  const { clusterDisplayNames } = insights;
  const { pending, refreshing } = network;
  const { zh } = shared;
  const [unclassifiedOpen, setUnclassifiedOpen] = useState<Record<string, boolean>>({});
  const draft = network.draftOf(site);
  const dirty = network.isDirty(site.name);
  return (
    <div className="refreshable-region" aria-busy={pending || refreshing}>
      <div className="site-network-board">
        <SiteTabs
          sites={data.sites}
          selectedSite={site.name}
          clusterDisplayNames={clusterDisplayNames}
          hubCounts={hubCounts}
          isDirty={network.isDirty}
          zh={zh}
          onSelectSite={selectSite}
        />
        <SiteDiscoveryEditor
          {...shared}
          site={site}
          display={siteDisplay(site, clusterDisplayNames)}
          draft={draft}
          dirty={dirty}
          validation={dirty || !site.discovery?.enabled ? validateDiscovery(draft, zh) : ""}
          notice={network.notices[site.name]}
          hubs={hubs}
          pending={pending}
          unclassifiedOpen={unclassifiedOpen[site.name] ?? Boolean(draft.includeUnclassified)}
          onToggleUnclassified={(isOpen) => setUnclassifiedOpen((current) => ({ ...current, [site.name]: isOpen }))}
          onUpdateDraft={(update) => network.updateDraft(site, update)}
          onDiscard={() => network.discard(site)}
          onSave={() => network.save(site)}
        />
      </div>
      <RefreshOverlay visible={refreshing} label={bilingual(zh)("正在刷新站点网络…", "Refreshing site network…")} />
    </div>
  );
}

function SiteWorkbench({ data, network, zh, navigate }: {
  data: SiteNetworkView;
  network: SiteDrafts;
  zh: boolean;
  navigate: Navigate;
}) {
  const chosen = useChosenSite(data, network.savedEvents, zh);
  const { site, selectSite, hubs, insights } = chosen;
  const [contextOpen, setContextOpen] = useState(true);
  const shared: SharedPanelProps = {
    siteHubs: hubs.filter((hub) => hub.site === site.name),
    clusterTitle: (id) => clusterTitle(id, insights.clusterDisplayNames),
    generationPending: isGenerationPending(data),
    readOnly: network.readOnly,
    zh,
  };
  return (
    <>
      <SiteBoard data={data} network={network} chosen={chosen} shared={shared} />
      <NetworkDiagnostics
        {...shared}
        data={data}
        selectedSite={site.name}
        selectedSiteData={site}
        contextOpen={contextOpen}
        insights={insights}
        onToggleContext={setContextOpen}
        onSelectSite={selectSite}
        onRefresh={() => void network.load(true)}
        onNavigateStations={() => navigate("stations")}
      />
    </>
  );
}

export function SiteNetworkSettingsPage({ zh, navigate }: { zh: boolean; navigate: Navigate }) {
  const t = bilingual(zh);
  const network = useSiteDrafts(zh);
  const { data, loading, refreshing } = network;
  return (
    <div className="page-content resource-page astribot-form-page site-network-page">
      <PageHeader zh={zh} navigate={navigate} refreshing={refreshing} onRefresh={() => void network.load(true)} />
      {data && <NetworkStatusBanner data={data} zh={zh} />}
      <ErrorBanners network={network} zh={zh} />
      {!data && loading && <p role="status">{t("正在读取站点网络…", "Loading site network…")}</p>}
      {data?.sites.length === 0 && (
        <section className="site-network-empty astribot-panel-card">
          <strong>{t("没有站点", "No sites")}</strong>
        </section>
      )}
      {data && data.sites.length > 0 && <SiteWorkbench data={data} network={network} zh={zh} navigate={navigate} />}
    </div>
  );
}
