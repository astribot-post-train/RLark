import { useState } from "react";
import { ApiError } from "../../api";
import { useAutoRefresh } from "../../hooks";
import { siteNetworkApi, type SiteNetworkDiscovery, type SiteNetworkSite, type SiteNetworkView } from "../siteNetworkApi";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import { sampleClock } from "../lib/stationFormat";
import type { SiteNotice } from "./SiteDiscoveryEditor";
import type { ScanEvent } from "./useSiteInsights";

const blankDiscovery: SiteNetworkDiscovery = {
  enabled: false,
  ranges: [""],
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

// Sends the settings typed for a site. The controller's status writes move the resourceVersion too: only settings
// other than those the draft started from are another administrator's, and those keep the draft's version, which the
// Gateway refuses.
async function sendDraft(site: string, { typed, startedFrom, resourceVersion }: Draft) {
  const latest = await siteNetworkApi.get();
  const latestSite = latest.sites.find((item) => item.name === site);
  const unchanged = JSON.stringify(latestSite?.discovery) === JSON.stringify(startedFrom);
  const ranges = typed.ranges.map((item) => item.trim()).filter(Boolean);
  return siteNetworkApi.updateDiscovery(site, {
    resourceVersion: unchanged ? latest.resourceVersion : resourceVersion,
    discovery: { ...typed, enabled: true, ranges },
  });
}

// What has been typed over each site's discovery and not saved yet.
function useUnsavedDrafts(data: SiteNetworkView | undefined) {
  const [unsaved, setUnsaved] = useState<Record<string, Draft | undefined>>({});

  // What is typed over a site, or a draft started from the settings shown.
  const draftFrom = (drafts: typeof unsaved, site: SiteNetworkSite): Draft =>
    drafts[site.name] ?? {
      typed: site.discovery ?? blankDiscovery,
      startedFrom: site.discovery,
      resourceVersion: data!.resourceVersion,
    };

  return {
    draftOf: (site: SiteNetworkSite) => draftFrom(unsaved, site),
    isDirty: (site: string) => Boolean(unsaved[site]),
    typeOver: (site: SiteNetworkSite, update: (current: SiteNetworkDiscovery) => SiteNetworkDiscovery) =>
      setUnsaved((current) => {
        const draft = draftFrom(current, site);
        return { ...current, [site.name]: { ...draft, typed: update(draft.typed) } };
      }),
    dropDraft: (site: string) => setUnsaved((current) => ({ ...current, [site]: undefined })),
  };
}

// What the last save of each site came to, said beside it, and the saves of this visit for the activity panel.
function useSaveReports(zh: boolean) {
  const t = bilingual(zh);
  const [notices, setNotices] = useState<Record<string, SiteNotice | undefined>>({});
  const [savedEvents, setSavedEvents] = useState<ScanEvent[]>([]);
  const setNotice = (site: string, notice?: SiteNotice) =>
    setNotices((current) => ({ ...current, [site]: notice }));

  const reportSaved = (site: string) => {
    setNotice(site, { text: t("设置已保存。", "Settings saved."), tone: "success" });
    const event: ScanEvent = {
      at: sampleClock(zh).format(new Date()),
      text: t(`${site} 扫描设置已保存`, `${site} discovery settings saved`),
      tone: "ok",
    };
    setSavedEvents((current) => [event, ...current].slice(0, 4));
  };
  const reportConflict = (site: string) =>
    setNotice(site, {
      text: t(
        "设置刚被其他管理员修改，已重新加载最新配置。请核对后再保存。",
        "Another administrator changed these settings. The latest configuration was reloaded. Review it before saving.",
      ),
      tone: "warning",
    });
  return { notices, savedEvents, clearNotice: (site: string) => setNotice(site), reportSaved, reportConflict };
}

// The site network with what has been typed over each site's discovery and not saved yet.
export function useSiteDrafts(zh: boolean) {
  const { setData, setReadOnly, ...network } = useSiteNetwork(zh);
  const { data, load } = network;
  const { draftOf, isDirty, typeOver, dropDraft } = useUnsavedDrafts(data);
  const { notices, savedEvents, clearNotice, reportSaved, reportConflict } = useSaveReports(zh);
  const { pending, error: actionError, setError, run } = useAction();

  const updateDraft = (site: SiteNetworkSite, update: (current: SiteNetworkDiscovery) => SiteNetworkDiscovery) => {
    typeOver(site, update);
    clearNotice(site.name);
  };

  const discard = (site: SiteNetworkSite) => {
    dropDraft(site.name);
    clearNotice(site.name);
    setError("");
  };

  const save = (site: SiteNetworkSite) => {
    const { name } = site;
    void run(async () => {
      clearNotice(name);
      try {
        setData(await sendDraft(name, draftOf(site)));
        dropDraft(name);
        reportSaved(name);
        await load(true);
      } catch (reason) {
        if (reason instanceof ApiError && reason.status === 409) {
          reportConflict(name);
          await load(true);
          dropDraft(name);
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
    draftOf: (site: SiteNetworkSite) => draftOf(site).typed,
    isDirty,
    updateDraft,
    discard,
    save,
  };
}
