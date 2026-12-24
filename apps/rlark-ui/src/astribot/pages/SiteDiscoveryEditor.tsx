import type { SiteNetworkDiscovery, SiteNetworkMember, SiteNetworkSite } from "../siteNetworkApi";
import { DiscoveryScanControl, useDiscoveryScan } from "../components/DiscoveryScan";
import { bilingual } from "../i18n";
import { SiteManagementRelay } from "./SiteManagementRelay";
import { SiteScanScope, type UpdateDraft } from "./SiteScanScope";

// Its key is the site: the scan state of one site is never shown for another.
function SiteScan({
  site,
  zh,
  disabledReason,
}: {
  site: string;
  zh: boolean;
  disabledReason?: string;
}) {
  const scan = useDiscoveryScan(site, zh);
  return (
    <DiscoveryScanControl {...scan} zh={zh} variant="secondary" disabledReason={disabledReason} />
  );
}

export type SiteNotice = { text: string; tone: "success" | "warning" };

interface SiteDiscoveryEditorProps {
  site: SiteNetworkSite;
  display: { title: string; clusterNames: string[] };
  draft: SiteNetworkDiscovery;
  dirty: boolean;
  validation: string;
  notice?: SiteNotice;
  hubs: SiteNetworkMember[];
  siteHubs: SiteNetworkMember[];
  clusterTitle: (id: string) => string;
  generationPending: boolean;
  readOnly: boolean;
  pending: boolean;
  unclassifiedOpen: boolean;
  zh: boolean;
  onToggleUnclassified: (open: boolean) => void;
  onUpdateDraft: UpdateDraft;
  onDiscard: () => void;
  onSave: () => void;
}

function scanDisabledReason({
  site,
  dirty,
  siteHubs,
  generationPending,
  readOnly,
  zh,
}: SiteDiscoveryEditorProps): string | undefined {
  const t = bilingual(zh);
  if (readOnly) return t("需要管理员权限", "Administrator access required");
  if (dirty || !site.discovery?.enabled) return t("请先保存扫描设置", "Save scan settings first");
  if (generationPending) return t("等待配置下发", "Waiting for settings to apply");
  if (siteHubs.length === 0) return t("站点没有 Hub", "No Hub at this site");
  return undefined;
}

function EditorActions({
  site,
  dirty,
  validation,
  readOnly,
  pending,
  zh,
  onDiscard,
  onSave,
}: SiteDiscoveryEditorProps) {
  const t = bilingual(zh);
  const nothingToSave = !dirty && Boolean(site.discovery?.enabled);
  return (
    <footer className="site-network-editor-actions">
      <span className="site-network-editor-note">
        {t("保存后约 30 秒生效", "Takes effect in about 30 seconds")}
      </span>
      {dirty && (
        <span className="site-network-unsaved">{t("有未保存的更改", "Unsaved changes")}</span>
      )}
      <button
        type="button"
        className="secondary-button"
        disabled={!dirty || pending}
        onClick={onDiscard}
      >
        {t("放弃更改", "Discard changes")}
      </button>
      <button
        type="button"
        className="primary-button"
        disabled={nothingToSave || pending || Boolean(validation) || readOnly}
        onClick={onSave}
      >
        {pending ? t("保存中…", "Saving…") : t("保存设置", "Save settings")}
      </button>
    </footer>
  );
}

export function SiteDiscoveryEditor(props: SiteDiscoveryEditorProps) {
  const { site, display, draft, notice, siteHubs, zh, onUpdateDraft } = props;
  const t = bilingual(zh);
  const locked = props.readOnly || props.pending;
  return (
    <section
      id="site-network-editor"
      className="site-network-workspace astribot-panel-card"
      role="tabpanel"
      aria-labelledby={`site-network-tab-${site.name}`}
    >
      <header className="astribot-panel-head site-network-editor-head">
        <div>
          <h3>{t("扫描配置", "Scan configuration")}</h3>
          <p>
            {display.title} · {t("站点", "Site")} {site.name} · {siteHubs.length} Hub
            {display.clusterNames.length !== 1 &&
              ` · ${display.clusterNames.join(" · ") || t("未关联集群", "No linked clusters")}`}
          </p>
        </div>
        <SiteScan key={site.name} site={site.name} zh={zh} disabledReason={scanDisabledReason(props)} />
      </header>

      <div className="site-network-editor-fields astribot-input-group">
        <SiteScanScope
          draft={draft}
          validation={props.validation}
          unclassifiedOpen={props.unclassifiedOpen}
          locked={locked}
          zh={zh}
          onToggleUnclassified={props.onToggleUnclassified}
          onUpdateDraft={onUpdateDraft}
        />
        <SiteManagementRelay
          from={draft.from}
          savedFrom={site.discovery?.from}
          hubs={props.hubs}
          siteHubs={siteHubs}
          clusterTitle={props.clusterTitle}
          locked={locked}
          zh={zh}
          onUpdateDraft={onUpdateDraft}
        />
      </div>

      {notice && (
        <p
          className={notice.tone === "warning" ? "site-network-warning" : "site-network-success"}
          role="status"
        >
          {notice.text}
        </p>
      )}
      <EditorActions {...props} />
    </section>
  );
}
