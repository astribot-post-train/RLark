import { Fragment, type ReactNode } from "react";
import { AlertTriangle, ChevronDown, ListFilter } from "lucide-react";
import { PageToolbar } from "../../components/shared";
import type { Copy } from "../../i18n";
import type { StationItem } from "../api";
import { CAMERA_FPS_OPTIONS, type CameraFps } from "../lib/cameras";
import { CAMERA_STREAMS_PER_VIEWER, LIVE_STREAM_CHOICES, type LiveStreamChoice } from "../lib/cameraLiveSettings";
import type { FleetOccupancyFilter, FleetPowerFilter, FleetSortKey, FleetViewMode } from "../lib/stationFleet";
import { FleetPagination } from "./CameraWallView";

export type SummaryFilter = "" | "robots" | "allClear" | "alerts" | "vendor" | "driver" | "powered" | "off" | "home" | "notHome" | "calling" | "camera" | "occupied" | "free" | "offline";

// A plain grid of tiles or rows: the open detail is a dialog, so nothing is inserted between the grid children
// and no measured row grouping is needed any more.
export function CardGrid<T extends StationItem>({ items, className, renderCard }: {
  items: T[];
  className: string;
  renderCard: (item: T) => ReactNode;
}) {
  return <div className={`stations-card-grid ${className}`}>
    {items.map((item) => <Fragment key={`${item.metadata.namespace}/${item.metadata.name}`}>{renderCard(item)}</Fragment>)}
  </div>;
}

// One cluster's robots under a toggle that folds them away.
export function StationGroupToggle({ name, online, total, alerts, collapsed, onToggle, zh }: {
  name: string;
  online: number;
  total: number;
  alerts: number;
  collapsed: boolean;
  onToggle: () => void;
  zh: boolean;
}) {
  return <button type="button" className="stations-group-toggle" aria-expanded={!collapsed} onClick={onToggle}>
    <ChevronDown size={14} aria-hidden="true" />
    <strong>{name}</strong>
    <small>{zh ? "在线" : "Online"} {online}/{total}</small>
    {alerts > 0 && <small className="stations-table-alert">{zh ? "异常" : "Alerts"} {alerts}</small>}
  </button>;
}

export function StationGroup(props: Parameters<typeof StationGroupToggle>[0] & { children: ReactNode }) {
  return <section className="stations-group stations-robot-group" aria-label={props.name}>
    <StationGroupToggle {...props} />
    {!props.collapsed && props.children}
  </section>;
}

// The site-node page's frame shared by the administrator's page and the robot operator's (guest) page: status tabs,
// view options, search and cluster, the fleet summary and filters. Each page fills in its own toolbar buttons,
// selection row, body and dialogs.
export function StationsSharedView({
  role, zh, copy, phase, phaseTabs, phaseCount, onPhase, view, onView, modes, cardPageSize, onCardPageSize, cardLive, onCardLive,
  liveStreams, onLiveStreams, fps, onFps, cardPage, cardPages, onCardPage, search, onSearch, searchCount, onRefresh, refreshing,
  clusters, clusterID, onCluster, toolbarExtras, belowToolbar, error, kpis, summaryFilter, onSummaryFilter, alertOnly, onAlertOnly,
  models, model, onModel, zones, zone, onZone, powerFilter, onPowerFilter, occupancy, onOccupancy, sort, onSort, wallControls,
  selection, children, footer, overlays,
}: {
  role: "admin" | "guest";
  zh: boolean;
  copy: Copy;
  phase: string;
  phaseTabs: { value: string; label: string }[];
  phaseCount: (value: string) => number;
  onPhase: (value: string) => void;
  view: FleetViewMode;
  onView: (mode: FleetViewMode) => void;
  modes: [FleetViewMode, string][];
  cardPageSize: number;
  onCardPageSize: (size: number) => void;
  cardLive: boolean;
  onCardLive: (live: boolean) => void;
  liveStreams: LiveStreamChoice;
  onLiveStreams: (choice: LiveStreamChoice) => void;
  fps: CameraFps;
  onFps: (fps: CameraFps) => void;
  cardPage: number;
  cardPages: number;
  onCardPage: (page: number) => void;
  search: string;
  onSearch: (value: string) => void;
  searchCount: number;
  onRefresh: () => void | Promise<void>;
  refreshing: boolean;
  clusters: { id: string; name: string; agentNamespace: string }[];
  clusterID: string;
  onCluster: (id: string) => void;
  toolbarExtras?: ReactNode;
  belowToolbar?: ReactNode;
  error?: string;
  kpis: { id: SummaryFilter; label: string; count: number }[];
  summaryFilter: SummaryFilter;
  onSummaryFilter: (id: SummaryFilter) => void;
  alertOnly: boolean;
  onAlertOnly: (on: boolean) => void;
  models: string[];
  model: string;
  onModel: (value: string) => void;
  zones: string[];
  zone: string;
  onZone: (value: string) => void;
  powerFilter: FleetPowerFilter;
  onPowerFilter: (value: FleetPowerFilter) => void;
  occupancy: FleetOccupancyFilter;
  onOccupancy: (value: FleetOccupancyFilter) => void;
  sort: FleetSortKey;
  onSort: (value: FleetSortKey) => void;
  wallControls?: ReactNode;
  selection?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  overlays?: ReactNode;
}) {
  return (
    <div className="page-content resource-page stations-page" data-stations-role={role}>
      <div className="stations-frame">
      <div className="stations-tabs-row">
        <div className="stations-phase-tabs" role="group" aria-label={zh ? "按状态筛选" : "Filter by status"}>
          {phaseTabs.map((tab) => <button key={tab.value} type="button" aria-pressed={phase === tab.value} className={phase === tab.value ? "is-active" : ""} onClick={() => onPhase(tab.value)}>
            {tab.label}<span>{phaseCount(tab.value)}</span>
          </button>)}
        </div>
        <div className="stations-view-options">
          {view === "cards" && <>
            <label>{zh ? "每页" : "Per page"} <select value={cardPageSize} onChange={(event) => onCardPageSize(Number(event.target.value))}>
              {[12, 24, 48, 96].map((size) => <option key={size}>{size}</option>)}
            </select></label>
            <div className="stations-segments" role="group" aria-label={zh ? "卡片预览模式" : "Card preview mode"}>
              <button type="button" aria-pressed={cardLive} onClick={() => onCardLive(true)}>{zh ? "实时流" : "Live"}</button>
              <button type="button" aria-pressed={!cardLive} onClick={() => onCardLive(false)}>{zh ? "省流抽帧" : "Snapshots"}</button>
            </div>
            <select value={liveStreams} aria-label={zh ? "最多几路实时流" : "Maximum live streams"}
              title={zh ? `最多同时几路实时流；“全部”是本页所有机器人，每人最多 ${CAMERA_STREAMS_PER_VIEWER} 路` : `How many robots stream at once; “All” is every robot on this page, at most ${CAMERA_STREAMS_PER_VIEWER} per viewer`}
              onChange={(event) => onLiveStreams(LIVE_STREAM_CHOICES.find((value) => String(value) === event.target.value)!)}>
              {LIVE_STREAM_CHOICES.map((choice) => <option key={choice} value={choice}>
                {choice === "all" ? `${zh ? "全部" : "All"} (≤ ${CAMERA_STREAMS_PER_VIEWER})` : zh ? `${choice} 路` : `${choice} ${choice === 1 ? "stream" : "streams"}`}
              </option>)}
            </select>
          </>}
          {view !== "table" && <select value={fps} aria-label={zh ? "相机帧率" : "Camera frame rate"} title={zh ? "所有画面（卡片、监控墙、放大预览）的实时流帧率" : "Live frame rate of every picture: cards, camera wall and enlarged preview"}
            onChange={(event) => onFps(Number(event.target.value) as CameraFps)}>
            {CAMERA_FPS_OPTIONS.map((rate) => <option key={rate} value={rate}>{rate} FPS</option>)}
          </select>}
          {view === "cards" && <FleetPagination page={cardPage} pageCount={cardPages} zh={zh} onPage={onCardPage} />}
        </div>
        <div className="stations-segments stations-view-switch" role="group" aria-label={zh ? "视图" : "View"}>
          {modes.map(([mode, label]) => <button key={mode} type="button" aria-pressed={view === mode} onClick={() => onView(mode)}>{label}</button>)}
        </div>
      </div>

      <div className="stations-toolbar">
        <PageToolbar
          placeholder={zh ? "搜索节点名或 UID" : "Search Node or UID"}
          value={search}
          onChange={onSearch}
          count={searchCount}
          copy={copy}
          onRefresh={onRefresh}
          refreshing={refreshing}
        />
        <label className="toolbar-filter stations-cluster-filter">
          <ListFilter size={16} />
          <select aria-label={zh ? "成员集群" : "Member cluster"} value={clusterID} onChange={(event) => onCluster(event.target.value)}>
            <option value="">{zh ? "所有集群" : "All clusters"}</option>
            {clusters.map((cluster) => <option key={cluster.id} value={cluster.id}>{cluster.name} ({cluster.agentNamespace})</option>)}
          </select>
        </label>
        {toolbarExtras}
      </div>

      {belowToolbar}

      {error && <div className="cert-error" role="alert" style={{ marginBottom: 12 }}>{error}</div>}

      <div className="stations-fleet-filters">
        <div className="stations-kpis" role="group" aria-label={zh ? "机群态势" : "Fleet summary"}>
          {kpis.map(({ id, label, count }) => <button type="button" key={id} data-metric={id} aria-pressed={summaryFilter === id}
            onClick={() => onSummaryFilter(id)}>
            <span>{label}</span><strong>{count}</strong>
          </button>)}
        </div>
        <button type="button" className="secondary-button" aria-pressed={alertOnly} onClick={() => onAlertOnly(!alertOnly)}>
          <AlertTriangle size={14} />{zh ? "仅看异常" : "Alerts only"}
        </button>
        <select aria-label={zh ? "型号" : "Model"} value={model} onChange={(event) => onModel(event.target.value)}>
          <option value="">{zh ? "所有型号" : "All models"}</option>{models.map((value) => <option key={value}>{value}</option>)}
        </select>
        <select aria-label={zh ? "区域" : "Zone"} value={zone} onChange={(event) => onZone(event.target.value)}>
          <option value="">{zh ? "所有区域" : "All zones"}</option>{zones.map((value) => <option key={value}>{value}</option>)}
        </select>
        <select aria-label={zh ? "电源与驱动" : "Power and driver"} value={powerFilter} onChange={(event) => onPowerFilter(event.target.value as FleetPowerFilter)}>
          <option value="all">{zh ? "所有电源与驱动态" : "All power and driver states"}</option>
          <option value="running">{zh ? "驱动就绪" : "Driver ready"}</option><option value="powered">{zh ? "已上电" : "Powered"}</option>
          <option value="off">{zh ? "未上电" : "Off"}</option><option value="alert">{zh ? "电源或驱动异常" : "Power or driver alert"}</option>
        </select>
        <select aria-label={zh ? "占用态" : "Occupancy"} value={occupancy} onChange={(event) => onOccupancy(event.target.value as FleetOccupancyFilter)}>
          <option value="all">{zh ? "所有占用态" : "All occupancy states"}</option>
          <option value="idle">{zh ? "空闲" : "Idle"}</option><option value="occupied">{zh ? "占用中" : "Occupied"}</option>
        </select>
        <select aria-label={zh ? "排序" : "Sort"} value={sort} onChange={(event) => onSort(event.target.value as FleetSortKey)}>
          <option value="name">{zh ? "按名称" : "By name"}</option><option value="alert">{zh ? "异常优先" : "Alerts first"}</option>
          <option value="heartbeat">{zh ? "最近上报" : "Latest report"}</option><option value="restarts">{zh ? "重启次数" : "Reboots"}</option>
        </select>
        {wallControls}
      </div>

      {selection}
      {children}
      {footer}
      </div>
      {overlays}
    </div>
  );
}
