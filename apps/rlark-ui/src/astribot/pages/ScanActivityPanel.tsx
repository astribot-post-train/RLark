import type { ReactNode } from "react";
import { Activity, Clock, Radar, RefreshCw, Server } from "lucide-react";
import type { SiteNetworkSite } from "../api";
import { DisclosureSummary } from "../components/DisclosureSummary";
import { bilingual } from "../i18n";
import { seenTime } from "../lib/machine.js";
import type { useSiteInsights } from "./useSiteInsights";

type Insights = ReturnType<typeof useSiteInsights>;

function ActivityCard({
  icon,
  title,
  note,
  aside,
  children,
}: {
  icon: ReactNode;
  title: string;
  note: string;
  aside?: ReactNode;
  children: ReactNode;
}) {
  return (
    <article className="site-network-card">
      <header className="astribot-panel-head site-network-card-head">
        <div>
          <h3>{icon}{title}</h3>
          <p>{note}</p>
        </div>
        {aside}
      </header>
      {children}
    </article>
  );
}

function ScanEvents({ insights, zh, onRefresh }: { insights: Insights; zh: boolean; onRefresh: () => void }) {
  const t = bilingual(zh);
  const events = insights.machinesRead ? insights.eventItems : [];
  return (
    <ActivityCard
      icon={<Activity size={15} />}
      title={t("最近扫描事件", "Recent scan activity")}
      note={t("扫描发现与设置变化", "Discoveries and settings changes")}
      aside={
        <button
          type="button"
          className="icon-button"
          onClick={onRefresh}
          aria-label={t("刷新扫描事件", "Refresh scan activity")}
        >
          <RefreshCw size={14} />
        </button>
      }
    >
      <ul className="site-network-event-list">
        {events.map((event, index) => (
          <li key={`${event.at}-${index}`}>
            <time><Clock size={11} />{event.at}</time>
            <i className={`site-network-event-dot is-${event.tone}`} aria-hidden="true" />
            <span>{event.text}</span>
          </li>
        ))}
        {events.length === 0 && (
          <li className="site-network-empty">
            {insights.machinesRead ? t("暂无扫描事件", "No scan activity yet") : t("正在读取…", "Loading…")}
          </li>
        )}
      </ul>
    </ActivityCard>
  );
}

function SiteLoadRow({
  load,
  share,
  scanned,
  selected,
  read,
  zh,
  onSelect,
}: {
  load: Insights["siteLoad"][number];
  // Its machines against the most any site has, in percent.
  share: number;
  scanned: boolean;
  selected: boolean;
  read: boolean;
  zh: boolean;
  onSelect: () => void;
}) {
  const scanTone = load.hubs ? "is-ok" : "is-warn";
  const unit = bilingual(zh)("台", load.count === 1 ? "machine" : "machines");
  return (
    <button
      type="button"
      className={`site-network-load-row${selected ? " is-current" : ""}`}
      onClick={onSelect}
    >
      <span className="site-network-load-head">
        <span>
          <i className={`site-network-site-dot ${scanned ? scanTone : "is-idle"}`} />
          {load.title}
          <small>{load.name}</small>
        </span>
        <span>
          {read ? `${load.count} ${unit}` : "—"} <small>· {load.hubs} Hub</small>
        </span>
      </span>
      <span className="site-network-load-bar">
        <i style={{ width: `${read ? share : 0}%` }} />
      </span>
    </button>
  );
}

function SiteLoad({
  sites,
  insights,
  selectedSite,
  zh,
  onSelectSite,
}: {
  sites: SiteNetworkSite[];
  insights: Insights;
  selectedSite: string;
  zh: boolean;
  onSelectSite: (site: string) => void;
}) {
  const t = bilingual(zh);
  const scanned = new Set(sites.filter((site) => site.discovery?.enabled).map((site) => site.name));
  return (
    <ActivityCard
      icon={<Radar size={15} />}
      title={t("站点发现负载", "Site discovery load")}
      note={t("各站点已有的发现记录", "Discovery records by site")}
    >
      <div className="site-network-load-list">
        {insights.siteLoad.map((load) => (
          <SiteLoadRow
            key={load.name}
            load={load}
            share={Math.round((load.count / insights.maxLoad) * 100)}
            scanned={scanned.has(load.name)}
            selected={load.name === selectedSite}
            read={insights.machinesRead}
            zh={zh}
            onSelect={() => onSelectSite(load.name)}
          />
        ))}
      </div>
      {insights.latestSeen && (
        <div className="site-network-load-foot">
          {t("最近发现", "Last seen")} {seenTime(insights.latestSeen, insights.now)}
        </div>
      )}
    </ActivityCard>
  );
}

function Fact({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div>
      <dt>{label}</dt>
      <dd>{value}</dd>
    </div>
  );
}

function RobotFacts({ insights, zh }: { insights: Insights; zh: boolean }) {
  const t = bilingual(zh);
  const { nodesRead, robots, robotsOnline, power, cameraStats, siteOnline } = insights;
  const powerText = [
    `${power.ready} ${t("正常", "ok")}`,
    `${power.fault} ${t("故障", "fault")}`,
    `${power.other} ${t("其他", "other")}`,
  ].join(" · ");
  const sitesText = siteOnline.map((site) => `${site.name} ${site.online}/${site.total}`).join(" · ");
  return (
    <dl className="site-network-robot-facts">
      <Fact label={t("机器人在线", "Robots online")} value={nodesRead ? `${robotsOnline}/${robots.length}` : "—"} />
      <Fact label={t("电源", "Power")} value={nodesRead && robots.length ? powerText : "—"} />
      <Fact
        label={t("相机", "Cameras")}
        value={nodesRead && cameraStats.total ? `${cameraStats.ok}/${cameraStats.total} ${t("正常", "ok")}` : "—"}
      />
      <Fact label={t("正在入网", "Joining")} value={insights.machinesRead ? insights.joining : "—"} />
      <Fact label={t("站点在线", "Sites online")} value={(nodesRead && sitesText) || "—"} />
    </dl>
  );
}

function RobotsCard({
  insights,
  zh,
  onNavigateStations,
}: {
  insights: Insights;
  zh: boolean;
  onNavigateStations: () => void;
}) {
  const t = bilingual(zh);
  const { error, nodesRead, robots, robotsOnline } = insights;
  const readState = nodesRead
    ? { className: "status-online", text: t("实时", "Live") }
    : { className: "status-stopped", text: t("读取中", "Loading") };
  const status = error ? { className: "status-failed", text: t("部分读取失败", "Partly unread") } : readState;
  return (
    <ActivityCard
      icon={<Server size={15} />}
      title={t("Astribot 机器人", "Astribot robots")}
      note={t("在线、电源、相机与站点", "Online, power, cameras and sites")}
      aside={
        <span className={`status ${status.className}`}>
          <i />
          {status.text}
        </span>
      }
    >
      <div className="site-network-robot-hero">
        <strong>{nodesRead ? robotsOnline : "—"}</strong>
        <span>{t("台在线", "online")}</span>
        <span className="status status-stopped">
          {nodesRead ? t(`共 ${robots.length} 台`, `${robots.length} total`) : "—"}
        </span>
      </div>
      <RobotFacts insights={insights} zh={zh} />
      <button type="button" className="secondary-button" onClick={onNavigateStations}>
        {t("查看场站节点", "View site nodes")}
      </button>
    </ActivityCard>
  );
}

export function ScanActivityPanel({
  sites,
  insights,
  selectedSite,
  zh,
  onSelectSite,
  onRefresh,
  onNavigateStations,
}: {
  sites: SiteNetworkSite[];
  insights: Insights;
  selectedSite: string;
  zh: boolean;
  onSelectSite: (site: string) => void;
  onRefresh: () => void;
  onNavigateStations: () => void;
}) {
  const t = bilingual(zh);
  return (
    <details className="site-network-activity astribot-disclosure">
      <DisclosureSummary title={t("扫描活动与设备状态", "Scan activity and device status")} />
      {insights.error && (
        <p className="site-network-warning" role="alert">
          {t(
            `读取失败，保留上次读到的数据：${insights.error}`,
            `Could not be read, showing the last data: ${insights.error}`,
          )}
        </p>
      )}
      <section className="site-network-bottom">
        <ScanEvents insights={insights} zh={zh} onRefresh={onRefresh} />
        <SiteLoad
          sites={sites}
          insights={insights}
          selectedSite={selectedSite}
          zh={zh}
          onSelectSite={onSelectSite}
        />
        <RobotsCard insights={insights} zh={zh} onNavigateStations={onNavigateStations} />
      </section>
    </details>
  );
}
