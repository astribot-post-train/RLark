import { CircleCheck, Layers3, Radar } from "lucide-react";
import type { SiteNetworkMember, SiteNetworkNodeClass, SiteNetworkSite } from "../siteNetworkApi";
import { DisclosureSummary } from "../components/DisclosureSummary";
import { bilingual } from "../i18n";
import { nodeClassLabel } from "../lib/nodeClass";
import { clusterNodeKey } from "../lib/stationKeys";

function SiteDetails({
  site,
  hubs,
  clusterTitle,
  zh,
}: {
  site: SiteNetworkSite;
  hubs: SiteNetworkMember[];
  clusterTitle: (id: string) => string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <section className="site-network-detail-section">
      <h4><Layers3 size={14} />{t("站点信息", "Site details")}</h4>
      <div className="site-network-chip-list">
        {site.clusters.map((cluster) => (
          <span className="site-network-cluster-chip" key={cluster}>{clusterTitle(cluster)}</span>
        ))}
      </div>
      <div className="site-network-detail-list">
        {hubs.map((hub) => (
          <div className="site-network-detail-item" key={clusterNodeKey(hub.clusterID, hub.nodeName)}>
            <strong>{hub.nodeName}</strong>
            <small>{clusterTitle(hub.clusterID)} · {hub.address}</small>
          </div>
        ))}
        {hubs.length === 0 && (
          <p className="muted">{t("无 Hub，不会扫描。", "No Hub, so this site will not scan.")}</p>
        )}
      </div>
    </section>
  );
}

function DiscoverableTypes({ nodeClasses, zh }: { nodeClasses: SiteNetworkNodeClass[]; zh: boolean }) {
  const t = bilingual(zh);
  const switched = (on: boolean) => (on ? t("已开启", "on") : t("关闭", "off"));
  return (
    <section className="site-network-detail-section">
      <h4><Radar size={14} />{t("可发现类型", "Discoverable types")}</h4>
      {nodeClasses.length ? (
        <div className="site-network-detail-list">
          {nodeClasses.map((item) => (
            <div className="site-network-detail-item" key={item.name}>
              <strong>{nodeClassLabel(item.name)}</strong>
              <small>
                {t("入口端口", "Entry port")} {item.entryPort ?? "—"} · {t("访问", "Access")}{" "}
                {switched(item.hasAccess)} · {t("发现", "Discovery")} {switched(item.hasDiscovery)}
              </small>
            </div>
          ))}
        </div>
      ) : (
        <p className="site-network-warning">
          {t(
            "没有可发现的类型，开启后也不会产生 Machine。",
            "No discoverable NodeClass is configured. Enabling discovery will not produce Machines.",
          )}
        </p>
      )}
      <div className="site-network-nonrobot">
        {t(
          "未匹配机型的 SSH 设备可在开启「未分类 SSH 候选」后出现，类型在入网时确认。",
          "SSH devices without a matching class can appear when unclassified candidates are enabled. Confirm their type when joining.",
        )}
      </div>
    </section>
  );
}

function FactoryHostKeys({ nodeClasses, zh }: { nodeClasses: SiteNetworkNodeClass[]; zh: boolean }) {
  const t = bilingual(zh);
  const known = nodeClasses
    .map(({ name, hostKeyFingerprints: keys = [] }) => ({ name, keys }))
    .filter(({ keys }) => keys.length > 0);
  const count = known.reduce((sum, { keys }) => sum + keys.length, 0);
  return (
    <section className="site-network-detail-section">
      <h4>
        <CircleCheck size={14} />
        {t(`工厂主机密钥（${count}）`, `Factory host keys (${count})`)}
      </h4>
      {count > 0 ? (
        <div className="site-network-detail-list">
          {known.map(({ name, keys }) => (
            <div className="site-network-detail-item" key={name}>
              <strong>{nodeClassLabel(name)}</strong>
              {keys.map((fingerprint) => (
                <code className="site-network-fingerprint" key={fingerprint}>{fingerprint}</code>
              ))}
            </div>
          ))}
        </div>
      ) : (
        <p className="muted">{t("没有配置工厂主机密钥。", "No factory host keys are configured.")}</p>
      )}
    </section>
  );
}

// The selected site's clusters and hubs, and the machine types every site can find.
export function SiteContextPanel({
  site,
  hubs,
  nodeClasses,
  clusterTitle,
  open,
  zh,
  onToggle,
}: {
  site: SiteNetworkSite;
  hubs: SiteNetworkMember[];
  nodeClasses: SiteNetworkNodeClass[];
  clusterTitle: (id: string) => string;
  open: boolean;
  zh: boolean;
  onToggle: (open: boolean) => void;
}) {
  return (
    <details
      className="site-network-context astribot-disclosure"
      open={open}
      onToggle={(event) => onToggle(event.currentTarget.open)}
    >
      <DisclosureSummary title={bilingual(zh)("站点与机型详情", "Site and model details")} />
      <aside className="site-network-details">
        <SiteDetails site={site} hubs={hubs} clusterTitle={clusterTitle} zh={zh} />
        <DiscoverableTypes nodeClasses={nodeClasses} zh={zh} />
        <FactoryHostKeys nodeClasses={nodeClasses} zh={zh} />
      </aside>
    </details>
  );
}
