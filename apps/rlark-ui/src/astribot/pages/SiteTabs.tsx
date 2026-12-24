import { Layers3 } from "lucide-react";
import type { SiteNetworkSite } from "../siteNetworkApi";
import { onTabKeyDown } from "../components/tabKeyboard";
import { bilingual } from "../i18n";
import { siteDisplay } from "../lib/siteNetwork";

function siteState(enabled: boolean, hubs: number, zh: boolean) {
  const t = bilingual(zh);
  if (!enabled) return { className: "is-idle", text: t("待配置", "Needs setup") };
  return hubs
    ? { className: "is-ok", text: t("已配置", "Configured") }
    : { className: "is-warn", text: t("无 Hub", "No Hub") };
}

export function SiteTabs({ sites, selectedSite, clusterDisplayNames, hubCounts, isDirty, zh, onSelectSite }: {
  sites: SiteNetworkSite[];
  selectedSite: string;
  clusterDisplayNames: Record<string, string>;
  hubCounts: Map<string, number>;
  isDirty: (site: string) => boolean;
  zh: boolean;
  onSelectSite: (site: string) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="site-network-sites" role="tablist" aria-label={t("站点", "Sites")}>
      {sites.map((site) => {
        const display = siteDisplay(site, clusterDisplayNames);
        const count = hubCounts.get(site.name) ?? 0;
        const state = siteState(Boolean(site.discovery?.enabled), count, zh);
        const active = site.name === selectedSite;
        return (
          <button
            type="button"
            role="tab"
            id={`site-network-tab-${site.name}`}
            aria-selected={active}
            aria-controls={active ? "site-network-editor" : undefined}
            tabIndex={active ? 0 : -1}
            className={`astribot-select-card site-network-site-row${active ? " is-active" : ""}`}
            key={site.name}
            onClick={() => onSelectSite(site.name)}
            onKeyDown={onTabKeyDown}
          >
            <span className="astribot-select-card-icon site-network-site-icon">
              <Layers3 size={17} aria-hidden="true" />
            </span>
            <span className="astribot-select-card-copy site-network-site-copy">
              <strong title={display.title}>{display.title}</strong>
              <small title={display.clusterNames.join(" · ") || undefined}>
                {t("站点", "Site")} {site.name} · {count} Hub
              </small>
            </span>
            <span className="site-network-site-meta">
              <span className={`astribot-status-pill site-network-site-state ${state.className}`}>{state.text}</span>
              {isDirty(site.name) && <span className="site-network-site-dirty">{t("未保存", "Unsaved")}</span>}
            </span>
          </button>
        );
      })}
    </div>
  );
}
