import { useState } from "react";
import { ApiError } from "../../api";
import { useAutoRefresh } from "../../hooks";
import { siteNetworkApi, type SiteNetworkDiscovery, type SiteNetworkSite, type SiteNetworkView } from "../siteNetworkApi";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import { validateDiscovery } from "../lib/siteNetwork";
import type { SiteNotice } from "./SiteDiscoveryEditor";
import type { ScanEvent } from "./useSiteInsights";

const blankDiscovery: SiteNetworkDiscovery = {
  enabled: false,
  ranges: [""],
  intervalSeconds: 30,
  from: { clusterID: "", nodeName: "" },
  includeUnclassified: false,
  sshPorts: [],
};

// The site network, read again every 30 s. readOnly: the Gateway refused this account.
function useSiteNetwork(zh: boolean) {
  const t = bilingual(zh);
  const [data, setData] = useState<SiteNetworkView>();
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [readOnly, setReadOnly] = useState(false);

  const load = async (quiet: boolean) => {
    if (quiet) setRefreshing(true);
    else setLoading(true);
    try {
      setData(await siteNetworkApi.get());
      setReadOnly(false);
      setLoadError("");
    } catch (reason) {
      const status = reason instanceof ApiError ? reason.status : undefined;
      if (status === 403) setReadOnly(true);
      setLoadError(
        status === 404
          ? t("站点网络尚未初始化。", "The site network has not been initialized.")
          : (reason as Error).message || t("站点网络读取失败。", "Could not load the site network."),
      );
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  };
  useAutoRefresh((initial) => load(!initial), 30000, [zh]);
  return { data, setData, loading, refreshing, loadError, readOnly, setReadOnly, load };
}

// A site's typed discovery, with the settings and the version it was started from.
type Draft = { typed: SiteNetworkDiscovery; startedFrom?: SiteNetworkDiscovery; resourceVersion: string };

// The site network with what has been typed over each site's discovery and not saved yet.
export function useSiteDrafts(zh: boolean) {
  const t = bilingual(zh);
  const { setData, setReadOnly, ...network } = useSiteNetwork(zh);
  const { data, readOnly, load } = network;
  const [unsaved, setUnsaved] = useState<Record<string, Draft | undefined>>({});
  const [notices, setNotices] = useState<Record<string, SiteNotice | undefined>>({});
  const [savedEvents, setSavedEvents] = useState<ScanEvent[]>([]);
  const { pending, error: actionError, setError, run } = useAction();

  const draftOf = (site: SiteNetworkSite) => unsaved[site.name]?.typed ?? site.discovery ?? blankDiscovery;
  const dropDraft = (site: string) => setUnsaved((current) => ({ ...current, [site]: undefined }));
  const setNotice = (site: string, notice?: SiteNotice) =>
    setNotices((current) => ({ ...current, [site]: notice }));

  const updateDraft = (site: SiteNetworkSite, update: (current: SiteNetworkDiscovery) => SiteNetworkDiscovery) => {
    setUnsaved((current) => {
      const draft = current[site.name] ?? {
        typed: site.discovery ?? blankDiscovery,
        startedFrom: site.discovery,
        resourceVersion: data!.resourceVersion,
      };
      return { ...current, [site.name]: { ...draft, typed: update(draft.typed) } };
    });
    setNotice(site.name);
  };

  const discard = (site: SiteNetworkSite) => {
    dropDraft(site.name);
    setNotice(site.name);
    setError("");
  };

  const showSaved = (site: string, saved: SiteNetworkView) => {
    setData(saved);
    dropDraft(site);
    setNotice(site, { text: t("设置已保存。", "Settings saved."), tone: "success" });
    const event: ScanEvent = {
      at: new Date().toLocaleTimeString(zh ? "zh-CN" : "en-GB", { hour12: false }),
      text: t(`${site} 扫描设置已保存`, `${site} discovery settings saved`),
      tone: "ok",
    };
    setSavedEvents((current) => [event, ...current].slice(0, 4));
  };

  const save = (site: SiteNetworkSite) => {
    const draft = draftOf(site);
    const problem = validateDiscovery(draft, zh);
    if (problem) {
      setError(problem);
      return;
    }
    if (readOnly) return;
    // A blank site is saved without a draft: from the settings shown.
    const { startedFrom, resourceVersion } =
      unsaved[site.name] ?? { startedFrom: site.discovery, resourceVersion: data!.resourceVersion };
    void run(async () => {
      setNotice(site.name);
      const ranges = draft.ranges.map((item) => item.trim()).filter(Boolean);
      try {
        // The controller's status writes move the resourceVersion too: only settings other than those the draft started
        // from are another administrator's, and those keep the draft's version, which the Gateway refuses.
        const latest = await siteNetworkApi.get();
        const latestSite = latest.sites.find((item) => item.name === site.name);
        const unchanged = JSON.stringify(latestSite?.discovery) === JSON.stringify(startedFrom);
        const saved = await siteNetworkApi.updateDiscovery(site.name, {
          resourceVersion: unchanged ? latest.resourceVersion : resourceVersion,
          discovery: { ...draft, enabled: true, ranges },
        });
        showSaved(site.name, saved);
        await load(true);
      } catch (reason) {
        if (reason instanceof ApiError && reason.status === 409) {
          setNotice(site.name, {
            text: t(
              "设置刚被其他管理员修改，已重新加载最新配置。请核对后再保存。",
              "Another administrator changed these settings. The latest configuration was reloaded. Review it before saving.",
            ),
            tone: "warning",
          });
          await load(true);
          dropDraft(site.name);
          return;
        }
        if (reason instanceof ApiError && reason.status === 403) setReadOnly(true);
        throw reason;
      }
    });
  };

  return {
    ...network,
    savedEvents,
    notices,
    pending,
    actionError,
    draftOf,
    isDirty: (site: string) => Boolean(unsaved[site]),
    updateDraft,
    discard,
    save,
  };
}
