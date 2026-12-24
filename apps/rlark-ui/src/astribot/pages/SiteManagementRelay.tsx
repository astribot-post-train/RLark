import { Layers3 } from "lucide-react";
import type { SiteNetworkDiscovery, SiteNetworkMember } from "../siteNetworkApi";
import { OptionSelect, type Option } from "../components/OptionSelect";
import { bilingual } from "../i18n";
import { clusterNodeKey } from "../lib/stationKeys";
import type { UpdateDraft } from "./SiteScanScope";

type HubRef = SiteNetworkDiscovery["from"];

const hubKey = (hub: HubRef) => clusterNodeKey(hub.clusterID, hub.nodeName);
const isChosen = (hub: HubRef | undefined): hub is HubRef => Boolean(hub?.clusterID && hub.nodeName);

function ScanningHubs({ hubs, zh }: { hubs: SiteNetworkMember[]; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <div className="site-network-site-hubs">
      <small>{t("本站点执行扫描的 Hub", "Scanning Hubs at this site")}</small>
      {hubs.length ? (
        <div className="site-network-hub-pills">
          {hubs.map((hub) => (
            <span className="site-network-hub-pill" key={hubKey(hub)}>
              <strong>{hub.nodeName}</strong>
              <span className="mono">{hub.address}</span>
            </span>
          ))}
        </div>
      ) : (
        <span className="site-network-hub-empty">
          {t(
            "当前站点没有已入网 Hub，保存后不会执行扫描。",
            "No enrolled Hub at this site; saving will not trigger scans.",
          )}
        </span>
      )}
    </div>
  );
}

function DialOutHub({
  from,
  hubs,
  hubLabel,
  locked,
  zh,
  onUpdateDraft,
}: {
  from: HubRef;
  hubs: SiteNetworkMember[];
  hubLabel: (hub: SiteNetworkMember) => string;
  locked: boolean;
  zh: boolean;
  onUpdateDraft: UpdateDraft;
}) {
  const t = bilingual(zh);
  const choose = (key: string) => {
    const hub = hubs.find((item) => hubKey(item) === key);
    onUpdateDraft((cur) => ({
      ...cur,
      from: { clusterID: hub?.clusterID ?? "", nodeName: hub?.nodeName ?? "" },
    }));
  };
  return (
    <label className="site-network-field">
      {t("管理面拨号 Hub", "Management-plane dial-out Hub")}
      <OptionSelect
        value={isChosen(from) ? hubKey(from) : ""}
        options={[
          ["", t("选择网络中的 Hub", "Select a network Hub")],
          ...hubs.map((hub): Option<string> => [hubKey(hub), hubLabel(hub)]),
        ]}
        disabled={locked}
        onChange={choose}
      />
    </label>
  );
}

// The Hub station-controller dials the site through, and the Hubs that scan it.
export function SiteManagementRelay({
  from,
  savedFrom,
  hubs,
  siteHubs,
  clusterTitle,
  locked,
  zh,
  onUpdateDraft,
}: {
  from: HubRef;
  savedFrom?: HubRef;
  hubs: SiteNetworkMember[];
  siteHubs: SiteNetworkMember[];
  clusterTitle: (id: string) => string;
  locked: boolean;
  zh: boolean;
  onUpdateDraft: UpdateDraft;
}) {
  const t = bilingual(zh);
  const hubLabel = (hub: SiteNetworkMember) =>
    `${clusterTitle(hub.clusterID)} · ${hub.nodeName} · ${hub.site} · ${hub.address}`;
  const savedLabel = () => {
    if (!isChosen(savedFrom)) return t("尚未选择", "Not selected");
    const hub = hubs.find((item) => hubKey(item) === hubKey(savedFrom));
    return hub ? hubLabel(hub) : `${clusterTitle(savedFrom.clusterID)} · ${savedFrom.nodeName}`;
  };
  return (
    <section className="site-network-editor-col site-network-relay">
      <div className="site-network-col-meta">
        <h4 className="site-network-group-title">
          <Layers3 size={16} aria-hidden="true" />
          {t("管理面连接", "Management connection")}
        </h4>
        <p className="site-network-group-desc">
          {t(
            "station-controller 从这里拨号连接 Hub 中继；它不是负责扫描的 Hub。",
            "station-controller dials through this Hub. It is not the scanner.",
          )}
        </p>
      </div>
      <div className="site-network-group-fields">
        <DialOutHub
          from={from}
          hubs={hubs}
          hubLabel={hubLabel}
          locked={locked}
          zh={zh}
          onUpdateDraft={onUpdateDraft}
        />
        <div className="site-network-readonly">
          <small>{t("已保存的拨号源", "Saved dial-out source")}</small>
          <span>{savedLabel()}</span>
        </div>
        <ScanningHubs hubs={siteHubs} zh={zh} />
      </div>
    </section>
  );
}
