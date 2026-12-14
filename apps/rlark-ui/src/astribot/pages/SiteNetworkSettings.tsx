import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, Boxes, ChevronLeft, Layers3, RefreshCw } from "lucide-react";
import { ApiError } from "../../api";
import { useAutoRefresh } from "../../hooks";
import { RefreshOverlay } from "../../components/shared";
import { useAction } from "../components/useAction";
import { siteDisplay, validateDiscovery } from "../lib/siteNetwork";
import { siteNetworkApi, type SiteNetworkDiscovery, type SiteNetworkSite, type SiteNetworkView } from "../api";
import { NetworkDiagnostics } from "./NetworkDiagnostics";
import { SiteDiscoveryEditor, type SiteNotice } from "./SiteDiscoveryEditor";
import { useSiteInsights, type ScanEvent, type ScanEventTone } from "./useSiteInsights";
import "../styles/forms.css";
import "./SiteNetworkSettings.css";

const defaultDiscovery = (site: SiteNetworkSite): SiteNetworkDiscovery =>
  site.discovery
    ? structuredClone(site.discovery)
    : {
        enabled: false,
        ranges: [""],
        intervalSeconds: 30,
        from: { clusterID: "", nodeName: "" },
        includeUnclassified: false,
        sshPorts: [],
      };

const siteState = (enabled: boolean, hubs: number) => (enabled ? (hubs ? "is-ok" : "is-warn") : "is-idle");

export function SiteNetworkSettingsPage({
  zh,
  navigate,
}: {
  zh: boolean;
  navigate: (id: string, sub?: string) => void;
}) {
  const [data, setData] = useState<SiteNetworkView>();
  const [drafts, setDrafts] = useState<Record<string, SiteNetworkDiscovery>>({});
  const [dirty, setDirty] = useState<Record<string, boolean>>({});
  const [selectedSite, setSelectedSite] = useState("");
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [notices, setNotices] = useState<Record<string, SiteNotice>>({});
  const [readOnly, setReadOnly] = useState(false);
  const [savedEvents, setSavedEvents] = useState<ScanEvent[]>([]);
  const [unclassifiedOpen, setUnclassifiedOpen] = useState<Record<string, boolean>>({});
  const [contextOpen, setContextOpen] = useState(true);
  const { pending, error: actionError, setError, run } = useAction();
  const dirtyRef = useRef(dirty);
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  useEffect(() => {
    dirtyRef.current = dirty;
  }, [dirty]);

  const hubs = useMemo(() => data?.members?.filter((member) => member.role === "Hub") ?? [], [data]);
  const hubsBySite = useMemo(() => {
    const map = new Map<string, typeof hubs>();
    for (const hub of hubs) {
      const list = map.get(hub.site) ?? [];
      list.push(hub);
      map.set(hub.site, list);
    }
    return map;
  }, [hubs]);
  const hubCountsBySite = useMemo(
    () => new Map([...hubsBySite].map(([site, list]) => [site, list.length])),
    [hubsBySite],
  );
  const insights = useSiteInsights(data, hubCountsBySite, savedEvents, zh);
  const { loadInsights } = insights;

  const load = useCallback(
    async (quiet = false) => {
      if (quiet) setRefreshing(true);
      else setLoading(true);
      try {
        const result = await siteNetworkApi.get();
        setData(result);
        setReadOnly(false);
        setLoadError("");
        setDrafts((cur) => {
          const next = { ...cur };
          for (const site of result.sites) if (!dirtyRef.current[site.name]) next[site.name] = defaultDiscovery(site);
          return next;
        });
        void loadInsights(result);
      } catch (reason) {
        if (reason instanceof ApiError && reason.status === 403) setReadOnly(true);
        setLoadError(
          reason instanceof ApiError && reason.status === 404
            ? zh ? "站点网络尚未初始化。" : "The site network has not been initialized."
            : (reason as Error).message || (zh ? "站点网络读取失败。" : "Could not load the site network."),
        );
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [loadInsights, zh],
  );

  useEffect(() => {
    void load();
  }, [load]);
  useAutoRefresh(() => load(true), 30000);

  useEffect(() => {
    const sites = data?.sites ?? [];
    if (sites.length === 0) {
      setSelectedSite("");
      return;
    }
    if (!sites.some((site) => site.name === selectedSite)) setSelectedSite(sites[0].name);
  }, [data, selectedSite]);

  const selectedSiteData = data?.sites.find((site) => site.name === selectedSite);
  const siteHubs = hubsBySite.get(selectedSite) ?? [];
  const selectedDisplay = selectedSiteData && siteDisplay(selectedSiteData, insights.clusterDisplayNames);
  const draft = selectedSiteData ? drafts[selectedSite] ?? defaultDiscovery(selectedSiteData) : undefined;
  const validation =
    selectedSiteData && draft && (dirty[selectedSite] || !selectedSiteData.discovery?.enabled)
      ? validateDiscovery(draft, zh)
      : "";
  const clusterTitle = (id: string) => insights.clusterDisplayNames[id]?.trim() || id;
  const generationPending = (data?.status?.observedGeneration ?? 0) < (data?.generation ?? 0);
  const unreachable = data?.status?.unreachable ?? [];
  const observedGeneration = data?.status?.observedGeneration;

  const clearNotice = (site: string) =>
    setNotices((cur) => {
      const { [site]: _, ...rest } = cur;
      return rest;
    });

  const updateDraft = (site: string, update: (current: SiteNetworkDiscovery) => SiteNetworkDiscovery) => {
    const currentSite = data?.sites.find((item) => item.name === site);
    if (!currentSite) return;
    setDrafts((cur) => ({ ...cur, [site]: update(cur[site] ?? defaultDiscovery(currentSite)) }));
    setDirty((cur) => ({ ...cur, [site]: true }));
    clearNotice(site);
  };

  const save = (site: SiteNetworkSite) => {
    const siteDraft = drafts[site.name] ?? defaultDiscovery(site);
    const siteValidation = validateDiscovery(siteDraft, zh);
    if (siteValidation) {
      setError(siteValidation);
      return;
    }
    if (readOnly) return;
    void run(async () => {
      clearNotice(site.name);
      try {
        await siteNetworkApi.updateDiscovery(site.name, {
          resourceVersion: data!.resourceVersion,
          discovery: {
            ...siteDraft,
            enabled: true,
            ranges: siteDraft.ranges.map((item) => item.trim()).filter(Boolean),
          },
        });
        dirtyRef.current = { ...dirtyRef.current, [site.name]: false };
        setDirty((cur) => ({ ...cur, [site.name]: false }));
        setNotices((cur) => ({
          ...cur,
          [site.name]: { text: zh ? "设置已保存。" : "Settings saved.", tone: "success" },
        }));
        const at = new Date().toLocaleTimeString(zh ? "zh-CN" : "en-GB", { hour12: false });
        setSavedEvents((cur) =>
          [
            {
              at,
              text: zh ? `${site.name} 扫描设置已保存` : `${site.name} discovery settings saved`,
              tone: "ok" as ScanEventTone,
            },
            ...cur,
          ].slice(0, 4),
        );
        await load(true);
      } catch (reason) {
        if (reason instanceof ApiError && reason.status === 409) {
          setNotices((cur) => ({
            ...cur,
            [site.name]: {
              text: zh
                ? "设置刚被其他管理员修改，已重新加载最新配置。请核对后再保存。"
                : "Another administrator changed these settings. The latest configuration was reloaded. Review it before saving.",
              tone: "warning",
            },
          }));
          dirtyRef.current = { ...dirtyRef.current, [site.name]: false };
          setDirty((cur) => ({ ...cur, [site.name]: false }));
          await load(true);
          return;
        }
        if (reason instanceof ApiError && reason.status === 403) setReadOnly(true);
        throw reason;
      }
    });
  };

  const selectSite = (site: string, focus = false) => {
    setSelectedSite(site);
    if (focus) requestAnimationFrame(() => tabRefs.current[site]?.focus());
  };

  return (
    <div className="page-content resource-page astribot-form-page site-network-page">
      <header className="astribot-page-head site-network-page-head">
        <div className="site-network-head-copy">
          <h2>{zh ? "站点扫描设置" : "Discovery Settings"}</h2>
          <p>
            {zh
              ? "选择站点，设置手动扫描的范围和管理面拨号 Hub。"
              : "Choose a site to configure its manual scan ranges and management dial-out Hub."}
          </p>
        </div>
        <div className="astribot-page-actions site-network-head-actions">
          <button type="button" className="secondary-button" onClick={() => navigate("stations", "models")}>
            <Boxes size={14} />
            {zh ? "机器人型号" : "Robot models"}
          </button>
          <button type="button" className="secondary-button" onClick={() => navigate("stations", "join")}>
            <ChevronLeft size={14} />
            {zh ? "返回入网" : "Back to joining"}
          </button>
          <button type="button" className="secondary-button" onClick={() => void load(true)} disabled={refreshing}>
            <RefreshCw size={14} />
            {zh ? "刷新" : "Refresh"}
          </button>
        </div>
      </header>

      {data && (unreachable.length > 0 || generationPending) && (
        <div className="site-network-inline-status" role="status">
          <AlertTriangle size={16} aria-hidden="true" />
          <span>
            {generationPending &&
              (zh
                ? `等待应用配置（${observedGeneration ?? "—"} / ${data.generation}）。`
                : `Waiting for configuration to apply (${observedGeneration ?? "—"} / ${data.generation}).`)}{" "}
            {unreachable.length > 0 &&
              (zh ? `不可达路径：${unreachable.join("、")}。` : `Unreachable paths: ${unreachable.join(", ")}.`)}
          </span>
        </div>
      )}

      {readOnly && (
        <div className="site-network-inline-status" role="alert">
          {zh ? "当前账号没有管理员权限，无法读取或保存扫描设置。" : "This account cannot read or save discovery settings."}
        </div>
      )}
      {loadError && (
        <div className="site-network-error" role="alert">
          {loadError}
          {!readOnly && (
            <button type="button" className="secondary-button" onClick={() => void load()}>
              {zh ? "重试" : "Retry"}
            </button>
          )}
        </div>
      )}
      {actionError && <div className="site-network-error" role="alert">{actionError}</div>}

      {loading && !data ? (
        <p role="status">{zh ? "正在读取站点网络…" : "Loading site network…"}</p>
      ) : data && data.sites.length === 0 ? (
        <section className="site-network-empty astribot-panel-card">
          <strong>{zh ? "没有站点" : "No sites"}</strong>
        </section>
      ) : (
        data && (
          <>
            <div className="refreshable-region" aria-busy={pending || refreshing}>
              <div className="site-network-board">
                <div className="site-network-sites" role="tablist" aria-label={zh ? "站点" : "Sites"}>
                  {data.sites.map((site) => {
                    const display = siteDisplay(site, insights.clusterDisplayNames);
                    const clusterNames = display.clusterNames.join(" · ");
                    const count = hubCountsBySite.get(site.name) ?? 0;
                    const enabled = Boolean(site.discovery?.enabled);
                    const active = site.name === selectedSite;
                    const isDirty = Boolean(dirty[site.name]);
                    return (
                      <button
                        type="button"
                        role="tab"
                        id={`site-network-tab-${site.name}`}
                        aria-selected={active}
                        aria-controls={active ? "site-network-editor" : undefined}
                        tabIndex={active ? 0 : -1}
                        ref={(element) => {
                          tabRefs.current[site.name] = element;
                        }}
                        className={`astribot-select-card site-network-site-row${active ? " is-active" : ""}`}
                        key={site.name}
                        onClick={() => selectSite(site.name)}
                        onKeyDown={(event) => {
                          const index = data.sites.findIndex((item) => item.name === site.name);
                          const nextIndex =
                            event.key === "ArrowRight"
                              ? (index + 1) % data.sites.length
                              : event.key === "ArrowLeft"
                                ? (index + data.sites.length - 1) % data.sites.length
                                : event.key === "Home"
                                  ? 0
                                  : event.key === "End"
                                    ? data.sites.length - 1
                                    : -1;
                          if (nextIndex >= 0) {
                            event.preventDefault();
                            selectSite(data.sites[nextIndex].name, true);
                          }
                        }}
                      >
                        <span className="astribot-select-card-icon site-network-site-icon">
                          <Layers3 size={17} aria-hidden="true" />
                        </span>
                        <span className="astribot-select-card-copy site-network-site-copy">
                          <strong title={display.title}>{display.title}</strong>
                          <small title={clusterNames || undefined}>
                            {zh ? "站点" : "Site"} {site.name} · {count} Hub
                          </small>
                        </span>
                        <span className="site-network-site-meta">
                          <span className={`astribot-status-pill site-network-site-state ${siteState(enabled, count)}`}>
                            {enabled ? (count ? (zh ? "已配置" : "Configured") : zh ? "无 Hub" : "No Hub") : zh ? "待配置" : "Needs setup"}
                          </span>
                          {isDirty && <span className="site-network-site-dirty">{zh ? "未保存" : "Unsaved"}</span>}
                        </span>
                      </button>
                    );
                  })}
                </div>

                {selectedSiteData && selectedDisplay && draft && (
                  <SiteDiscoveryEditor
                    site={selectedSiteData}
                    display={selectedDisplay}
                    draft={draft}
                    dirty={Boolean(dirty[selectedSite])}
                    validation={validation}
                    notice={notices[selectedSite]}
                    hubs={hubs}
                    siteHubs={siteHubs}
                    clusterTitle={clusterTitle}
                    generationPending={generationPending}
                    readOnly={readOnly}
                    pending={pending}
                    unclassifiedOpen={unclassifiedOpen[selectedSite] ?? Boolean(draft.includeUnclassified)}
                    zh={zh}
                    onToggleUnclassified={(isOpen) =>
                      setUnclassifiedOpen((cur) => ({ ...cur, [selectedSite]: isOpen }))
                    }
                    onUpdateDraft={(update) => updateDraft(selectedSite, update)}
                    onDiscard={() => {
                      setDrafts((cur) => ({ ...cur, [selectedSite]: defaultDiscovery(selectedSiteData) }));
                      setDirty((cur) => ({ ...cur, [selectedSite]: false }));
                      clearNotice(selectedSite);
                      setError("");
                    }}
                    onSave={() => save(selectedSiteData)}
                  />
                )}
              </div>
              <RefreshOverlay visible={refreshing} label={zh ? "正在刷新站点网络…" : "Refreshing site network…"} />
            </div>

            <NetworkDiagnostics
              data={data}
              selectedSite={selectedSite}
              selectedSiteData={selectedSiteData}
              siteHubs={siteHubs}
              clusterTitle={clusterTitle}
              generationPending={generationPending}
              readOnly={readOnly}
              contextOpen={contextOpen}
              insights={insights}
              zh={zh}
              onToggleContext={setContextOpen}
              onSelectSite={(site) => selectSite(site)}
              onRefresh={() => void load(true)}
              onNavigateStations={() => navigate("stations")}
            />
          </>
        )
      )}
    </div>
  );
}
