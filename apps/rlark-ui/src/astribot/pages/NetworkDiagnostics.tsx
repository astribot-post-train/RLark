import { Activity, ChevronDown, CircleCheck, Clock, Layers3, Radar, RefreshCw, Server } from "lucide-react";
import { PublicRelays } from "../components/PublicRelays";
import type { SiteNetworkMember, SiteNetworkSite, SiteNetworkView } from "../api";

import {seenTime} from "../lib/machine.js";
import type { useSiteInsights } from "./useSiteInsights";

const classDisplayName = (name: string) => (name === "s1u" ? "S1U" : name);
const siteDotState = (enabled: boolean, hubs: number) => (enabled ? (hubs ? "is-ok" : "is-warn") : "is-idle");

function conditionView(
  data: SiteNetworkView,
  name: string,
  okText: readonly [string, string],
  badText: readonly [string, string],
  badTone: "is-bad" | "is-warn",
  zh: boolean,
) {
  const item = data.status?.conditions?.find((c) => c.type === name);
  const lang = zh ? 0 : 1;
  const detail = item
    ? `${name} · ${item.status}${item.reason ? ` · ${item.reason}` : ""}${item.message ? ` — ${item.message}` : ""}`
    : `${name} · ${zh ? "未知" : "Unknown"}`;
  if (item?.status === "True") return { tone: "is-ok", text: okText[lang], detail };
  if (item?.status === "False") return { tone: badTone, text: badText[lang], detail };
  return { tone: "is-idle", text: zh ? "未知" : "Unknown", detail };
}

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
  const ready = conditionView(data, "Ready", ["就绪", "Ready"], ["未就绪", "Not ready"], "is-bad", zh);
  const connected = conditionView(
    data,
    "FullyConnected",
    ["全部可达", "All reachable"],
    ["存在不可达", "Unreachable paths"],
    "is-warn",
    zh,
  );
  const observedGeneration = data.status?.observedGeneration;
  const hostKeyCount = data.nodeClasses.reduce((count, item) => count + (item.hostKeyFingerprints?.length ?? 0), 0);

  const robotStatus = insights.error
    ? { className: "status-failed", text: zh ? "部分读取失败" : "Partly unread" }
    : insights.nodesRead
      ? { className: "status-online", text: zh ? "实时" : "Live" }
      : { className: "status-stopped", text: zh ? "读取中" : "Loading" };

  return (
    <details className="site-network-diagnostics astribot-panel-card astribot-disclosure">
      <summary className="site-network-diagnostics-summary">
        <span className="site-network-diagnostics-title">
          <Activity size={16} aria-hidden="true" />
          {zh ? "网络状态与诊断" : "Network status and diagnostics"}
        </span>
        <div className="site-network-health" aria-label={zh ? "站点网络健康" : "Site network health"}>
          <span className={`site-network-health-item ${ready.tone}`} title={ready.detail}>
            <i />
            <span><small>{zh ? "网络就绪" : "Ready"}</small><strong>{ready.text}</strong></span>
          </span>
          <span className={`site-network-health-item ${connected.tone}`} title={connected.detail}>
            <i />
            <span><small>{zh ? "全部互通" : "Connected"}</small><strong>{connected.text}</strong></span>
          </span>
          <span
            className={`site-network-health-item ${generationPending ? "is-warn" : "is-ok"}`}
            title={`${zh ? "配置版本" : "Generation"} · ${observedGeneration ?? "—"} / ${data.generation ?? "—"}`}
          >
            <i />
            <span>
              <small>{zh ? "配置版本" : "Generation"}</small>
              <strong>{observedGeneration ?? "—"} / {data.generation ?? "—"}</strong>
            </span>
          </span>
        </div>
        <ChevronDown className="astribot-disclosure-chevron" size={16} aria-hidden="true" />
      </summary>
      <div className="site-network-diagnostic-body">
        <PublicRelays zh={zh} disabled={readOnly} />
        <details
          className="site-network-context astribot-disclosure"
          open={contextOpen}
          onToggle={(event) => onToggleContext(event.currentTarget.open)}
        >
          <summary>
            <span>{zh ? "站点与机型详情" : "Site and model details"}</span>
            <ChevronDown className="astribot-disclosure-chevron" size={15} aria-hidden="true" />
          </summary>
          <aside className="site-network-details">
            <section className="site-network-detail-section">
              <h4><Layers3 size={14} />{zh ? "站点信息" : "Site details"}</h4>
              <div className="site-network-chip-list">
                {selectedSiteData?.clusters.map((cluster) => (
                  <span className="site-network-cluster-chip" key={cluster}>{clusterTitle(cluster)}</span>
                ))}
              </div>
              <div className="site-network-detail-list">
                {siteHubs.length ? (
                  siteHubs.map((hub) => (
                    <div className="site-network-detail-item" key={`${hub.clusterID}/${hub.nodeName}`}>
                      <strong>{hub.nodeName}</strong>
                      <small>{clusterTitle(hub.clusterID)} · {hub.address}</small>
                    </div>
                  ))
                ) : (
                  <p className="muted">{zh ? "无 Hub，不会扫描。" : "No Hub, so this site will not scan."}</p>
                )}
              </div>
            </section>
            <section className="site-network-detail-section">
              <h4><Radar size={14} />{zh ? "可发现类型" : "Discoverable types"}</h4>
              {data.nodeClasses.length ? (
                <div className="site-network-detail-list">
                  {data.nodeClasses.map((item) => (
                    <div className="site-network-detail-item" key={item.name}>
                      <strong>{classDisplayName(item.name)}</strong>
                      <small>
                        {zh ? "入口端口" : "Entry port"} {item.entryPort ?? "—"} · {zh ? "访问" : "Access"}{" "}
                        {item.hasAccess ? (zh ? "已开启" : "on") : zh ? "关闭" : "off"} · {zh ? "发现" : "Discovery"}{" "}
                        {item.hasDiscovery ? (zh ? "已开启" : "on") : zh ? "关闭" : "off"}
                      </small>
                    </div>
                  ))}
                </div>
              ) : (
                <p className="site-network-warning">
                  {zh ? "没有可发现的类型，开启后也不会产生 Machine。" : "No discoverable NodeClass is configured. Enabling discovery will not produce Machines."}
                </p>
              )}
              <div className="site-network-nonrobot">
                {zh
                  ? "未匹配机型的 SSH 设备可在开启「未分类 SSH 候选」后出现，类型在入网时确认。"
                  : "SSH devices without a matching class can appear when unclassified candidates are enabled. Confirm their type when joining."}
              </div>
            </section>
            <section className="site-network-detail-section">
              <h4>
                <CircleCheck size={14} />
                {zh ? `工厂主机密钥（${hostKeyCount}）` : `Factory host keys (${hostKeyCount})`}
              </h4>
              {hostKeyCount > 0 ? (
                <div className="site-network-detail-list">
                  {data.nodeClasses.map(
                    (item) =>
                      (item.hostKeyFingerprints ?? []).length > 0 && (
                        <div className="site-network-detail-item" key={item.name}>
                          <strong>{classDisplayName(item.name)}</strong>
                          {(item.hostKeyFingerprints ?? []).map((fingerprint) => (
                            <code className="site-network-fingerprint" key={`${item.name}/${fingerprint}`}>
                              {fingerprint}
                            </code>
                          ))}
                        </div>
                      ),
                  )}
                </div>
              ) : (
                <p className="muted">{zh ? "没有配置工厂主机密钥。" : "No factory host keys are configured."}</p>
              )}
            </section>
          </aside>
        </details>

        <details className="site-network-rules-panel astribot-disclosure">
          <summary>
            <span>{zh ? "扫描范围与限制" : "Scanning scope and limits"}</span>
            <span className="site-network-rules-meta">{zh ? "5 条 · 所有站点共用" : "5 rules · shared by all sites"}</span>
            <ChevronDown className="astribot-disclosure-chevron" size={15} aria-hidden="true" />
          </summary>
          <ul className="site-network-rules">
            <li>{zh ? "自动识别依赖 NodeClass.spec.discovery.hostKeyFingerprints。未匹配的 SSH 设备只能作为未分类候选出现。" : "Automatic classification relies on NodeClass.spec.discovery.hostKeyFingerprints. Unmatched SSH devices can appear as unclassified candidates."}</li>
            <li>{zh ? "Hub 直连的私网也会扫描；大于 /22 的网段只扫描 Hub 所在的 /22。" : "Hub-connected private networks are scanned too. For networks wider than /22, only the Hub's /22 is scanned."}</li>
            <li>{zh ? "多个站点网段重叠时可能出现重复 Machine。" : "Overlapping site ranges may produce duplicate Machine records."}</li>
            <li>{zh ? "设置约 30 秒生效；已有 Machine 不会自动删除。" : "Changes take effect in about 30 seconds. Existing Machines are not deleted automatically."}</li>
            <li>{zh ? "没有已入网 Hub 的站点不会扫描。" : "A site without an enrolled Hub will not scan."}</li>
          </ul>
        </details>

        <details className="site-network-activity astribot-disclosure">
          <summary>
            <span>{zh ? "扫描活动与设备状态" : "Scan activity and device status"}</span>
            <ChevronDown className="astribot-disclosure-chevron" size={15} aria-hidden="true" />
          </summary>
          {insights.error && (
            <p className="site-network-warning" role="alert">
              {zh ? `读取失败，保留上次读到的数据：${insights.error}` : `Could not be read, showing the last data: ${insights.error}`}
            </p>
          )}
          <section className="site-network-bottom">
            <article className="site-network-card">
              <header className="site-network-card-head">
                <div>
                  <h3><Activity size={15} />{zh ? "最近扫描事件" : "Recent scan activity"}</h3>
                  <p>{zh ? "扫描发现与设置变化" : "Discoveries and settings changes"}</p>
                </div>
                <button type="button" className="icon-button" onClick={onRefresh} aria-label={zh ? "刷新扫描事件" : "Refresh scan activity"}>
                  <RefreshCw size={14} />
                </button>
              </header>
              <ul className="site-network-event-list">
                {!insights.machinesRead || insights.eventItems.length === 0 ? (
                  <li className="site-network-empty">
                    {insights.machinesRead ? (zh ? "暂无扫描事件" : "No scan activity yet") : zh ? "正在读取…" : "Loading…"}
                  </li>
                ) : (
                  insights.eventItems.map((event, index) => (
                    <li key={`${event.at}-${index}`}>
                      <time><Clock size={11} />{event.at}</time>
                      <i className={`site-network-event-dot is-${event.tone}`} aria-hidden="true" />
                      <span>{event.text}</span>
                    </li>
                  ))
                )}
              </ul>
            </article>

            <article className="site-network-card">
              <header className="site-network-card-head">
                <div>
                  <h3><Radar size={15} />{zh ? "站点发现负载" : "Site discovery load"}</h3>
                  <p>{zh ? "各站点已有的发现记录" : "Discovery records by site"}</p>
                </div>
              </header>
              <div className="site-network-load-list">
                {insights.siteLoad.map((site) => (
                  <button
                    type="button"
                    key={site.name}
                    className={`site-network-load-row${site.name === selectedSite ? " is-current" : ""}`}
                    onClick={() => onSelectSite(site.name)}
                  >
                    <span className="site-network-load-head">
                      <span>
                        <i className={`site-network-site-dot ${siteDotState(Boolean(data.sites.find((item) => item.name === site.name)?.discovery?.enabled), site.hubs)}`} />
                        {site.title}
                        <small>{site.name}</small>
                      </span>
                      <span>
                        {insights.machinesRead ? `${site.count} ${zh ? "台" : site.count === 1 ? "machine" : "machines"}` : "—"} <small>· {site.hubs} Hub</small>
                      </span>
                    </span>
                    <span className="site-network-load-bar">
                      <i style={{ width: `${insights.machinesRead ? Math.round((site.count / insights.maxLoad) * 100) : 0}%` }} />
                    </span>
                  </button>
                ))}
              </div>
              {insights.latestSeen && (
                <div className="site-network-load-foot">
                  {zh ? "最近发现" : "Last seen"} {seenTime(insights.latestSeen, insights.now)}
                </div>
              )}
            </article>

            <article className="site-network-card">
              <header className="site-network-card-head">
                <div>
                  <h3><Server size={15} />{zh ? "Astribot 机器人" : "Astribot robots"}</h3>
                  <p>{zh ? "在线、电源、相机与站点" : "Online, power, cameras and sites"}</p>
                </div>
                <span className={`status ${robotStatus.className}`}>
                  <i />
                  {robotStatus.text}
                </span>
              </header>
              <div className="site-network-robot-hero">
                <strong>{insights.nodesRead ? insights.robotsOnline : "—"}</strong>
                <span>{zh ? "台在线" : "online"}</span>
                <span className="status status-stopped">
                  {!insights.nodesRead ? "—" : zh ? `共 ${insights.robots.length} 台` : `${insights.robots.length} total`}
                </span>
              </div>
              <dl className="site-network-robot-facts">
                <div>
                  <dt>{zh ? "机器人在线" : "Robots online"}</dt>
                  <dd>{insights.nodesRead ? `${insights.robotsOnline}/${insights.robots.length}` : "—"}</dd>
                </div>
                <div>
                  <dt>{zh ? "电源" : "Power"}</dt>
                  <dd>
                    {insights.nodesRead && insights.robots.length
                      ? `${insights.power.ready} ${zh ? "正常" : "ok"} · ${insights.power.fault} ${zh ? "故障" : "fault"} · ${insights.power.other} ${zh ? "其他" : "other"}`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>{zh ? "相机" : "Cameras"}</dt>
                  <dd>
                    {insights.nodesRead && insights.cameraStats.total
                      ? `${insights.cameraStats.ok}/${insights.cameraStats.total} ${zh ? "正常" : "ok"}`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>{zh ? "正在入网" : "Joining"}</dt>
                  <dd>{insights.machinesRead ? insights.joining : "—"}</dd>
                </div>
                <div>
                  <dt>{zh ? "站点在线" : "Sites online"}</dt>
                  <dd>
                    {insights.nodesRead && insights.siteOnline.length
                      ? insights.siteOnline.map((item) => `${item.name} ${item.online}/${item.total}`).join(" · ")
                      : "—"}
                  </dd>
                </div>
              </dl>
              <button type="button" className="secondary-button" onClick={onNavigateStations}>
                {zh ? "查看场站节点" : "View site nodes"}
              </button>
            </article>
          </section>
        </details>
      </div>
    </details>
  );
}
