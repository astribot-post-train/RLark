import { useState } from "react";
import { ChevronDown, Layers3, Plus, Radar, Trash2 } from "lucide-react";
import { DiscoveryScanControl, useDiscoveryScan } from "../components/DiscoveryScan";
import type { SiteNetworkDiscovery, SiteNetworkMember, SiteNetworkSite } from "../api";
import { parseSSHPorts } from "../lib/siteNetwork";

function SiteScan({
  site,
  zh,
  disabledReason,
  variant = "secondary",
}: {
  site: string;
  zh: boolean;
  disabledReason?: string;
  variant?: "primary" | "secondary";
}) {
  const scan = useDiscoveryScan(site, zh);
  return <DiscoveryScanControl {...scan} zh={zh} variant={variant} disabledReason={disabledReason} />;
}

export type SiteNotice = { text: string; tone: "success" | "warning" };

export function SiteDiscoveryEditor({
  site,
  display,
  draft,
  dirty,
  validation,
  notice,
  hubs,
  siteHubs,
  clusterTitle,
  generationPending,
  readOnly,
  pending,
  unclassifiedOpen,
  zh,
  onToggleUnclassified,
  onUpdateDraft,
  onDiscard,
  onSave,
}: {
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
  onUpdateDraft: (update: (current: SiteNetworkDiscovery) => SiteNetworkDiscovery) => void;
  onDiscard: () => void;
  onSave: () => void;
}) {
  // What was typed is shown while it still says the draft's ports; another site or a discard shows the draft's.
  const [typedPorts, setTypedPorts] = useState("");
  const draftPorts = (draft.sshPorts ?? []).join(", ");
  const portsText = parseSSHPorts(typedPorts).join(", ") === draftPorts ? typedPorts : draftPorts;
  const savedFrom = site.discovery?.from;
  const selectedFrom =
    savedFrom && hubs.find((hub) => hub.clusterID === savedFrom.clusterID && hub.nodeName === savedFrom.nodeName);
  const hubLabel = (hub: SiteNetworkMember) =>
    `${clusterTitle(hub.clusterID)} · ${hub.nodeName} · ${hub.site} · ${hub.address}`;

  const scanDisabledReason = readOnly
    ? zh ? "需要管理员权限" : "Administrator access required"
    : dirty || !site.discovery?.enabled
      ? zh ? "请先保存扫描设置" : "Save scan settings first"
      : generationPending
        ? zh ? "等待配置下发" : "Waiting for settings to apply"
        : !siteHubs.length
          ? zh ? "站点没有 Hub" : "No Hub at this site"
          : undefined;

  return (
    <section
      id="site-network-editor"
      className="site-network-workspace astribot-panel-card"
      role="tabpanel"
      aria-labelledby={`site-network-tab-${site.name}`}
    >
      <header className="site-network-editor-head">
        <div>
          <h3>{zh ? "扫描配置" : "Scan configuration"}</h3>
          <p>
            {display.title} · {zh ? "站点" : "Site"} {site.name} · {siteHubs.length} Hub
            {display.clusterNames.length !== 1 &&
              ` · ${display.clusterNames.join(" · ") || (zh ? "未关联集群" : "No linked clusters")}`}
          </p>
        </div>
        <SiteScan key={site.name} site={site.name} zh={zh} variant="secondary" disabledReason={scanDisabledReason} />
      </header>

      <div className="site-network-editor-fields astribot-input-group">
        <section className="site-network-editor-col">
          <div className="site-network-col-meta">
            <h4 className="site-network-group-title">
              <Radar size={16} aria-hidden="true" />
              {zh ? "扫描范围" : "Scan scope"}
            </h4>
            <p className="site-network-group-desc">
              {zh
                ? "每次扫描包含 Hub 直连的私网，可在此补充额外 IPv4 网段。"
                : "Each scan includes Hub-connected private networks. Add extra IPv4 ranges here."}
            </p>
          </div>
          <div className="site-network-group-fields">
            <div className="site-network-field-head">
              <strong>{zh ? "额外扫描网段" : "Additional scan ranges"}</strong>
              <small>{zh ? "支持 1–8 条不重复 IPv4 网段（/22 到 /32）" : "1–8 unique IPv4 prefixes (/22 to /32)"}</small>
            </div>
            <div className="site-network-ranges">
              {draft.ranges.map((range, index) => (
                <div className="site-network-range-row" key={index}>
                  <input
                    aria-label={zh ? `网段 ${index + 1}` : `Range ${index + 1}`}
                    value={range}
                    disabled={readOnly || pending}
                    placeholder="192.168.31.0/24"
                    onChange={(event) =>
                      onUpdateDraft((cur) => ({
                        ...cur,
                        ranges: cur.ranges.map((item, at) => (at === index ? event.target.value : item)),
                      }))
                    }
                  />
                  <button
                    type="button"
                    className="icon-button"
                    aria-label={zh ? "删除网段" : "Remove range"}
                    disabled={readOnly || pending || draft.ranges.length <= 1}
                    onClick={() =>
                      onUpdateDraft((cur) => ({
                        ...cur,
                        ranges: cur.ranges.filter((_, at) => at !== index),
                      }))
                    }
                  >
                    <Trash2 size={14} />
                  </button>
                </div>
              ))}
              <div className="site-network-range-actions">
                <button
                  type="button"
                  className="secondary-button"
                  disabled={readOnly || pending || draft.ranges.length >= 8}
                  onClick={() => onUpdateDraft((cur) => ({ ...cur, ranges: [...cur.ranges, ""] }))}
                >
                  <Plus size={14} />
                  {zh ? "添加网段" : "Add range"}
                </button>
                <span>{draft.ranges.length} / 8 {zh ? "条 · /22 到 /32" : "ranges · /22 to /32"}</span>
              </div>
              {validation && <small className="site-network-inline-error" role="alert">{validation}</small>}
            </div>
            <details
              className="site-network-advanced astribot-disclosure"
              open={unclassifiedOpen}
              onToggle={(event) => onToggleUnclassified(event.currentTarget.open)}
            >
              <summary>
                <span>{zh ? "未分类 SSH 候选" : "Unclassified SSH candidates"}</span>
                <span className={`site-network-toggle-pill${draft.includeUnclassified ? " is-on" : ""}`}>
                  {draft.includeUnclassified ? (zh ? "已开启" : "On") : zh ? "已关闭" : "Off"}
                </span>
                <ChevronDown className="astribot-disclosure-chevron" size={15} aria-hidden="true" />
              </summary>
              <div className="site-network-advanced-fields">
                <label className="site-network-switch">
                  <input
                    type="checkbox"
                    checked={Boolean(draft.includeUnclassified)}
                    disabled={readOnly || pending}
                    onChange={(event) => onUpdateDraft((cur) => ({ ...cur, includeUnclassified: event.target.checked }))}
                  />
                  <span className="site-network-switch-track" aria-hidden="true" />
                  <span>
                    <strong>{zh ? "发现未分类 SSH 候选" : "Discover unclassified SSH candidates"}</strong>
                    <small>
                      {zh
                        ? "不登录、不检查机器内容；入网时再选择类型。"
                        : "No login or host inspection. Choose the machine type at join time."}
                    </small>
                  </span>
                </label>
                {draft.includeUnclassified && (
                  <label className="site-network-field">
                    {zh ? "额外 SSH 端口" : "Additional SSH ports"}
                    <input
                      type="text"
                      inputMode="numeric"
                      value={portsText}
                      disabled={readOnly || pending}
                      placeholder="22, 2222"
                      onChange={(event) => {
                        const sshPorts = parseSSHPorts(event.target.value);
                        setTypedPorts(event.target.value);
                        onUpdateDraft((cur) => ({ ...cur, sshPorts }));
                      }}
                    />
                    <small>{zh ? "逗号分隔，最多 4 个端口；留空时扫描 22。" : "Comma-separated, up to 4 ports. Empty uses port 22."}</small>
                  </label>
                )}
              </div>
            </details>
          </div>
        </section>

        <section className="site-network-editor-col site-network-relay">
          <div className="site-network-col-meta">
            <h4 className="site-network-group-title">
              <Layers3 size={16} aria-hidden="true" />
              {zh ? "管理面连接" : "Management connection"}
            </h4>
            <p className="site-network-group-desc">
              {zh
                ? "station-controller 从这里拨号连接 Hub 中继；它不是负责扫描的 Hub。"
                : "station-controller dials through this Hub. It is not the scanner."}
            </p>
          </div>
          <div className="site-network-group-fields">
            <label className="site-network-field">
              {zh ? "管理面拨号 Hub" : "Management-plane dial-out Hub"}
              <select
                value={draft.from.clusterID && draft.from.nodeName ? `${draft.from.clusterID}/${draft.from.nodeName}` : ""}
                disabled={readOnly || pending}
                onChange={(event) => {
                  const hub = hubs.find((item) => `${item.clusterID}/${item.nodeName}` === event.target.value);
                  onUpdateDraft((cur) => ({
                    ...cur,
                    from: { clusterID: hub?.clusterID ?? "", nodeName: hub?.nodeName ?? "" },
                  }));
                }}
              >
                <option value="">{zh ? "选择网络中的 Hub" : "Select a network Hub"}</option>
                {hubs.map((hub) => (
                  <option key={`${hub.clusterID}/${hub.nodeName}`} value={`${hub.clusterID}/${hub.nodeName}`}>
                    {hubLabel(hub)}
                  </option>
                ))}
              </select>
            </label>
            <div className="site-network-readonly">
              <small>{zh ? "已保存的拨号源" : "Saved dial-out source"}</small>
              <span>
                {selectedFrom
                  ? hubLabel(selectedFrom)
                  : savedFrom?.clusterID && savedFrom.nodeName
                    ? `${clusterTitle(savedFrom.clusterID)} · ${savedFrom.nodeName}`
                    : zh ? "尚未选择" : "Not selected"}
              </span>
            </div>
            <div className="site-network-site-hubs">
              <small>{zh ? "本站点执行扫描的 Hub" : "Scanning Hubs at this site"}</small>
              {siteHubs.length ? (
                <div className="site-network-hub-pills">
                  {siteHubs.map((hub) => (
                    <span className="site-network-hub-pill" key={`${hub.clusterID}/${hub.nodeName}`}>
                      <strong>{hub.nodeName}</strong>
                      <span className="mono">{hub.address}</span>
                    </span>
                  ))}
                </div>
              ) : (
                <span className="site-network-hub-empty">
                  {zh ? "当前站点没有已入网 Hub，保存后不会执行扫描。" : "No enrolled Hub at this site; saving will not trigger scans."}
                </span>
              )}
            </div>
          </div>
        </section>
      </div>

      {notice?.text && (
        <p className={notice.tone === "warning" ? "site-network-warning" : "site-network-success"} role="status">
          {notice.text}
        </p>
      )}
      <footer className="site-network-editor-actions">
        <span className="site-network-editor-note">{zh ? "保存后约 30 秒生效" : "Takes effect in about 30 seconds"}</span>
        {dirty && <span className="site-network-unsaved">{zh ? "有未保存的更改" : "Unsaved changes"}</span>}
        <button type="button" className="secondary-button" disabled={!dirty || pending} onClick={onDiscard}>
          {zh ? "放弃更改" : "Discard changes"}
        </button>
        <button
          type="button"
          className="primary-button"
          disabled={(!dirty && Boolean(site.discovery?.enabled)) || pending || !!validation || readOnly}
          onClick={onSave}
        >
          {pending ? (zh ? "保存中…" : "Saving…") : zh ? "保存设置" : "Save settings"}
        </button>
      </footer>
    </section>
  );
}
