import { Fragment, type ReactNode } from "react";
import { AlertTriangle, ChevronDown, ListFilter } from "lucide-react";
import { PageToolbar } from "../../components/shared";
import type { Copy } from "../../i18n";
import type { StationItem } from "../api";
import { bilingual } from "../i18n";
import { CAMERA_FPS_OPTIONS, type CameraFps } from "../lib/cameras";
import {
  CAMERA_STREAMS_PER_VIEWER,
  LIVE_STREAM_CHOICES,
  type LiveStreamChoice,
} from "../lib/cameraLiveSettings";
import type {
  FleetOccupancyFilter,
  FleetPowerFilter,
  FleetSortKey,
  FleetViewMode,
  SummaryFilter,
} from "../lib/stationFleet";
import { FleetPagination } from "../components/FleetPagination";

export type { SummaryFilter };

export interface StationsPhaseControl {
  value: string;
  tabs: { value: string; label: string }[];
  count: (value: string) => number;
  onChange: (value: string) => void;
}

export interface StationsViewControl {
  mode: FleetViewMode;
  onChange: (mode: FleetViewMode) => void;
  modes: [FleetViewMode, string][];
  cardPageSize: number;
  onCardPageSize: (size: number) => void;
  // The live-stream settings; the guest page shows snapshots only and leaves them out.
  live?: {
    cardLive: boolean;
    onCardLive: (live: boolean) => void;
    liveStreams: LiveStreamChoice;
    onLiveStreams: (choice: LiveStreamChoice) => void;
    fps: CameraFps;
    onFps: (fps: CameraFps) => void;
  };
  cardPage: number;
  cardPages: number;
  onCardPage: (page: number) => void;
}

export interface StationsToolbarControl {
  search: string;
  onSearch: (value: string) => void;
  searchCount: number;
  onRefresh: () => void | Promise<void>;
  refreshing: boolean;
  clusters: { id: string; name: string; agentNamespace: string }[];
  clusterID: string;
  onCluster: (id: string) => void;
  extras?: ReactNode;
  below?: ReactNode;
}

export interface StationsFilterControl {
  kpis: { id: SummaryFilter; label: string; count: number }[];
  summary: SummaryFilter;
  onSummary: (id: SummaryFilter) => void;
  alertOnly: boolean;
  onAlertOnly: (on: boolean) => void;
  // What only a page that reads the Nodes can filter by; without it the sorts by report and reboots are left out too.
  node?: {
    models: string[];
    model: string;
    onModel: (value: string) => void;
    zones: string[];
    zone: string;
    onZone: (value: string) => void;
    occupancy: FleetOccupancyFilter;
    onOccupancy: (value: FleetOccupancyFilter) => void;
  };
  power: FleetPowerFilter;
  onPower: (value: FleetPowerFilter) => void;
  sort: FleetSortKey;
  onSort: (value: FleetSortKey) => void;
  wallControls?: ReactNode;
}

export function CardGrid<T extends StationItem>({
  items,
  className,
  renderCard,
}: {
  items: T[];
  className: string;
  renderCard: (item: T) => ReactNode;
}) {
  return (
    <div className={`stations-card-grid ${className}`}>
      {items.map((item) => (
        <Fragment key={`${item.metadata.namespace}/${item.metadata.name}`}>
          {renderCard(item)}
        </Fragment>
      ))}
    </div>
  );
}

// One cluster's robots under a toggle that folds them away.
export function StationGroupToggle({
  name,
  online,
  total,
  alerts,
  collapsed,
  onToggle,
  zh,
}: {
  name: string;
  online: number;
  total: number;
  alerts: number;
  collapsed: boolean;
  onToggle: () => void;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <button
      type="button"
      className="stations-group-toggle"
      aria-expanded={!collapsed}
      onClick={onToggle}
    >
      <ChevronDown size={14} aria-hidden="true" />
      <strong>{name}</strong>
      <small>
        {t("在线", "Online")} {online}/{total}
      </small>
      {alerts > 0 && (
        <small className="stations-table-alert">
          {t("异常", "Alerts")} {alerts}
        </small>
      )}
    </button>
  );
}

export function StationGroup(
  props: Parameters<typeof StationGroupToggle>[0] & { children: ReactNode },
) {
  return (
    <section className="stations-group stations-robot-group" aria-label={props.name}>
      <StationGroupToggle {...props} />
      {!props.collapsed && props.children}
    </section>
  );
}

function streamChoiceLabel(choice: LiveStreamChoice, zh: boolean): string {
  const t = bilingual(zh);
  if (choice === "all") return `${t("全部", "All")} (≤ ${CAMERA_STREAMS_PER_VIEWER})`;
  return t(`${choice} 路`, `${choice} ${choice === 1 ? "stream" : "streams"}`);
}

function StationsTabsRow({
  phase,
  view,
  zh,
}: {
  phase: StationsPhaseControl;
  view: StationsViewControl;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const live = view.live;
  return (
    <div className="stations-tabs-row">
      <div className="stations-phase-tabs" role="group" aria-label={t("按状态筛选", "Filter by status")}>
        {phase.tabs.map((tab) => (
          <button
            key={tab.value}
            type="button"
            aria-pressed={phase.value === tab.value}
            className={phase.value === tab.value ? "is-active" : ""}
            onClick={() => phase.onChange(tab.value)}
          >
            {tab.label}
            <span>{phase.count(tab.value)}</span>
          </button>
        ))}
      </div>
      <div className="stations-view-options">
        {view.mode === "cards" && (
          <>
            <label>
              {t("每页", "Per page")}{" "}
              <select
                value={view.cardPageSize}
                onChange={(event) => view.onCardPageSize(Number(event.target.value))}
              >
                {[12, 24, 48, 96].map((size) => (
                  <option key={size}>{size}</option>
                ))}
              </select>
            </label>
            {live && (
              <>
                <div className="stations-segments" role="group" aria-label={t("卡片预览模式", "Card preview mode")}>
                  <button type="button" aria-pressed={live.cardLive} onClick={() => live.onCardLive(true)}>
                    {t("实时流", "Live")}
                  </button>
                  <button type="button" aria-pressed={!live.cardLive} onClick={() => live.onCardLive(false)}>
                    {t("省流抽帧", "Snapshots")}
                  </button>
                </div>
                <select
                  value={live.liveStreams}
                  aria-label={t("最多几路实时流", "Maximum live streams")}
                  title={t(
                    `最多同时几路实时流；“全部”是本页所有机器人，每人最多 ${CAMERA_STREAMS_PER_VIEWER} 路`,
                    `How many robots stream at once; “All” is every robot on this page, at most ${CAMERA_STREAMS_PER_VIEWER} per viewer`,
                  )}
                  onChange={(event) => {
                    const match = LIVE_STREAM_CHOICES.find((value) => String(value) === event.target.value);
                    if (match !== undefined) live.onLiveStreams(match);
                  }}
                >
                  {LIVE_STREAM_CHOICES.map((choice) => (
                    <option key={choice} value={choice}>
                      {streamChoiceLabel(choice, zh)}
                    </option>
                  ))}
                </select>
              </>
            )}
          </>
        )}
        {live && view.mode !== "table" && (
          <select
            value={live.fps}
            aria-label={t("相机帧率", "Camera frame rate")}
            title={t(
              "所有画面（卡片、监控墙、放大预览）的实时流帧率",
              "Live frame rate of every picture: cards, camera wall and enlarged preview",
            )}
            onChange={(event) => live.onFps(Number(event.target.value) as CameraFps)}
          >
            {CAMERA_FPS_OPTIONS.map((rate) => (
              <option key={rate} value={rate}>
                {rate} FPS
              </option>
            ))}
          </select>
        )}
        {view.mode === "cards" && (
          <FleetPagination page={view.cardPage} pageCount={view.cardPages} zh={zh} onPage={view.onCardPage} />
        )}
      </div>
      <div className="stations-segments stations-view-switch" role="group" aria-label={t("视图", "View")}>
        {view.modes.map(([mode, label]) => (
          <button
            key={mode}
            type="button"
            aria-pressed={view.mode === mode}
            onClick={() => view.onChange(mode)}
          >
            {label}
          </button>
        ))}
      </div>
    </div>
  );
}

function StationsFleetFilters({
  filters,
  zh,
}: {
  filters: StationsFilterControl;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const node = filters.node;
  return (
    <div className="stations-fleet-filters">
      <div className="stations-kpis" role="group" aria-label={t("机群态势", "Fleet summary")}>
        {filters.kpis.map(({ id, label, count }) => (
          <button
            type="button"
            key={id}
            data-metric={id}
            aria-pressed={filters.summary === id}
            onClick={() => filters.onSummary(id)}
          >
            <span>{label}</span>
            <strong>{count}</strong>
          </button>
        ))}
      </div>
      <button
        type="button"
        className="secondary-button"
        aria-pressed={filters.alertOnly}
        onClick={() => filters.onAlertOnly(!filters.alertOnly)}
      >
        <AlertTriangle size={14} />
        {t("仅看异常", "Alerts only")}
      </button>
      {node && (
        <>
          <select
            aria-label={t("型号", "Model")}
            value={node.model}
            onChange={(event) => node.onModel(event.target.value)}
          >
            <option value="">{t("所有型号", "All models")}</option>
            {node.models.map((value) => (
              <option key={value}>{value}</option>
            ))}
          </select>
          <select
            aria-label={t("区域", "Zone")}
            value={node.zone}
            onChange={(event) => node.onZone(event.target.value)}
          >
            <option value="">{t("所有区域", "All zones")}</option>
            {node.zones.map((value) => (
              <option key={value}>{value}</option>
            ))}
          </select>
        </>
      )}
      <select
        aria-label={t("电源与驱动", "Power and driver")}
        value={filters.power}
        onChange={(event) => filters.onPower(event.target.value as FleetPowerFilter)}
      >
        <option value="all">{t("所有电源与驱动态", "All power and driver states")}</option>
        <option value="running">{t("驱动就绪", "Driver ready")}</option>
        <option value="powered">{t("已上电", "Powered")}</option>
        <option value="off">{t("未上电", "Off")}</option>
        <option value="alert">{t("电源或驱动异常", "Power or driver alert")}</option>
      </select>
      {node && (
        <select
          aria-label={t("占用态", "Occupancy")}
          value={node.occupancy}
          onChange={(event) => node.onOccupancy(event.target.value as FleetOccupancyFilter)}
        >
          <option value="all">{t("所有占用态", "All occupancy states")}</option>
          <option value="idle">{t("空闲", "Idle")}</option>
          <option value="occupied">{t("占用中", "Occupied")}</option>
        </select>
      )}
      <select
        aria-label={t("排序", "Sort")}
        value={filters.sort}
        onChange={(event) => filters.onSort(event.target.value as FleetSortKey)}
      >
        <option value="name">{t("按名称", "By name")}</option>
        <option value="alert">{t("异常优先", "Alerts first")}</option>
        {node && <option value="heartbeat">{t("最近上报", "Latest report")}</option>}
        {node && <option value="restarts">{t("重启次数", "Reboots")}</option>}
      </select>
      {filters.wallControls}
    </div>
  );
}

// The site-node page's frame shared by the administrator's page and the robot operator's (guest) page: status tabs,
// view options, search and cluster, the fleet summary and filters. Each page fills in its own toolbar buttons,
// selection row, body and dialogs.
export function StationsSharedView({
  role,
  zh,
  copy,
  phase,
  view,
  toolbar,
  filters,
  error,
  selection,
  children,
  footer,
  overlays,
}: {
  role: "admin" | "guest";
  zh: boolean;
  copy: Copy;
  phase: StationsPhaseControl;
  view: StationsViewControl;
  toolbar: StationsToolbarControl;
  filters: StationsFilterControl;
  error?: string;
  selection?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  overlays?: ReactNode;
}) {
  const t = bilingual(zh);
  return (
    <div className="page-content resource-page stations-page" data-stations-role={role}>
      <div className="stations-frame">
        <StationsTabsRow phase={phase} view={view} zh={zh} />

        <div className="stations-toolbar">
          <PageToolbar
            placeholder={t("搜索节点名或 UID", "Search Node or UID")}
            value={toolbar.search}
            onChange={toolbar.onSearch}
            count={toolbar.searchCount}
            copy={copy}
            onRefresh={toolbar.onRefresh}
            refreshing={toolbar.refreshing}
          />
          <label className="toolbar-filter stations-cluster-filter">
            <ListFilter size={16} />
            <select
              aria-label={t("成员集群", "Member cluster")}
              value={toolbar.clusterID}
              onChange={(event) => toolbar.onCluster(event.target.value)}
            >
              <option value="">{t("所有集群", "All clusters")}</option>
              {toolbar.clusters.map((cluster) => (
                <option key={cluster.id} value={cluster.id}>
                  {cluster.name} ({cluster.agentNamespace})
                </option>
              ))}
            </select>
          </label>
          {toolbar.extras}
        </div>

        {toolbar.below}

        {error && (
          <div className="cert-error stations-error" role="alert">
            {error}
          </div>
        )}

        <StationsFleetFilters filters={filters} zh={zh} />

        {selection}
        {children}
        {footer}
      </div>
      {overlays}
    </div>
  );
}
