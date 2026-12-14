import { useEffect, useMemo, useState, type ReactNode } from "react";
import { copy } from "../../i18n";
import type { StationItem } from "../api";
import { DEFAULT_CAMERA_FPS, type CameraCell, type CameraFps, type CameraView } from "../lib/cameras";
import type { LiveStreamChoice } from "../lib/cameraLiveSettings";

import {type RobotPowerAction} from "../lib/robotPower.js";
import {robotPowerDesired} from "../lib/robotPower.js";
import {robotPowerAfter} from "../lib/robotPower.js";
import { stationPhase } from "../lib/stationDisplay";
import {
  computeFleetSummary, extractStationMeta, filterAndSortFleetItems, matchesSummaryFilter,
  type FleetOccupancyFilter, type FleetPowerFilter, type FleetSortKey, type FleetStation, type FleetViewMode,
} from "../lib/stationFleet";
import { CameraPreviewDialog } from "../pages/CameraPreviewDialog";
import { CameraWallView, FleetPagination, WALL_PAGE_SIZE } from "../pages/CameraWallView";
import { StationCard } from "../pages/StationCard";
import { StationDetailDialog } from "../pages/StationDetailDialog";
import { CardGrid, StationGroup, StationsSharedView, type SummaryFilter } from "../pages/StationsSharedView";
import {
  actionLabels,
  asFleet,
  guestCameraMedia,
  guestHeadWallCells,
  guestHoldReady,
  guestPictureCells,
  guestRestartReady,
  guestSelectable,
  guestStationKey,
  type Action,
  type RobotStation,
} from "./client";

const phaseTabs = [
  { value: "", label: "全部" },
  { value: "Bound", label: "在线" },
  { value: "Offline", label: "离线" },
  { value: "Conflict", label: "冲突" },
  { value: "Retired", label: "已移除" },
];
const modes: [FleetViewMode, string][] = [["cards", "卡片"], ["wall", "监控墙"]];
const idleRecheck = { pending: false, run: () => {} };
const idleRejoin = { liveKey: "guest-operator", notice: "", pending: false, reason: "", press: () => {}, manual: () => {} };
const metaKey = (item: StationItem) => `${item.metadata.namespace}/${item.metadata.name}`;

interface GuestFilterState {
  search: string;
  clusterID: string;
  phase: string;
  summaryFilter: SummaryFilter;
  alertOnly: boolean;
  model: string;
  zone: string;
  powerFilter: FleetPowerFilter;
  occupancy: FleetOccupancyFilter;
  sort: FleetSortKey;
}

const initialFilters: GuestFilterState = {
  search: "", clusterID: "", phase: "", summaryFilter: "", alertOnly: false,
  model: "", zone: "", powerFilter: "all", occupancy: "all", sort: "name",
};

function computeGuestFleetData(
  stations: RobotStation[],
  filters: GuestFilterState,
  view: FleetViewMode,
  cardPage: number,
  cardPageSize: number,
  wallPage: number,
) {
  const fleet = stations.map(asFleet);
  const stationByKey = new Map(stations.map((s) => [guestStationKey(s), s]));
  const metaByKey = new Map(fleet.map((item) => [metaKey(item), extractStationMeta(item)]));
  const clusters = [...new Map(stations.filter((s) => s.spec.clusterID).map((s) =>
    [s.spec.clusterID, { id: s.spec.clusterID, name: s.spec.clusterID, agentNamespace: s.metadata.namespace || s.spec.clusterID }])).values()];
  const metrics = computeFleetSummary(fleet);
  const visible = filterAndSortFleetItems(fleet, {
    q: filters.search, cluster: filters.clusterID, model: filters.model, zone: filters.zone,
    power: filters.powerFilter, occupancy: filters.occupancy, alertOnly: filters.alertOnly, sort: filters.sort,
  }).filter((item) => {
    const itemPhase = stationPhase(item);
    return (!filters.phase || itemPhase === filters.phase)
      && matchesSummaryFilter(metaByKey.get(metaKey(item))!, itemPhase, filters.summaryFilter);
  });
  const metas = [...metaByKey.values()];
  const models = [...new Set(metas.map((item) => item.model).filter(Boolean))].sort();
  const zones = [...new Set(metas.map((item) => item.zone).filter(Boolean))].sort();
  const cardPages = Math.max(1, Math.ceil(visible.length / cardPageSize));
  const currentCardPage = Math.min(cardPage, cardPages);
  const pageItems = visible.slice((currentCardPage - 1) * cardPageSize, currentCardPage * cardPageSize);
  const wallPages = Math.max(1, Math.ceil(visible.length / WALL_PAGE_SIZE));
  const currentWallPage = Math.min(wallPage, wallPages);
  const kpis: { id: SummaryFilter; label: string; count: number }[] = [
    { id: "", label: "机器人总数", count: metrics.robots },
    { id: "allClear", label: "完全正常", count: metas.filter((m) => m.allClear).length },
    { id: "alerts", label: "需关注异常", count: metrics.alerts },
    { id: "driver", label: "驱动就绪", count: metrics.driverReady },
    { id: "powered", label: "未启动驱动", count: metas.filter((m) => m.powerBucket === "powered").length },
    { id: "off", label: "未上电", count: metas.filter((m) => m.powerBucket === "off").length },
    { id: "offline", label: "离线", count: metrics.byPhase.Offline },
  ];
  const groups = new Map<string, FleetStation[]>();
  for (const item of view === "cards" ? pageItems : visible) {
    const id = item.clusterID || item.metadata.namespace;
    groups.set(id, [...(groups.get(id) ?? []), item]);
  }
  return { stationByKey, metaByKey, clusters, visible, models, zones, cardPages, currentCardPage, wallPages, currentWallPage, kpis, groups };
}

// The hold button reports press and release for pointer, Space and Enter; restart is one press.
function GuestRobotActions({ station, busy, holdKey, onHoldStart, onHoldEnd, onRestart }: {
  station: RobotStation; busy: boolean; holdKey: string;
  onHoldStart: (station: RobotStation) => void; onHoldEnd: () => void; onRestart: () => void;
}) {
  const key = guestStationKey(station);
  const holdKeys = (event: { key: string }) => event.key === " " || event.key === "Enter";
  return <>
    <div className="station-tile-action-group is-pose" role="group" aria-label="回位">
      <button type="button" className="station-tile-action station-operator-hold"
        disabled={!guestHoldReady(station) || busy || Boolean(holdKey && holdKey !== key)}
        aria-pressed={holdKey === key} aria-describedby="hold-instructions"
        onPointerDown={(event) => {
          if (event.button !== 0 || !event.isPrimary) return;
          event.currentTarget.setPointerCapture(event.pointerId);
          onHoldStart(station);
        }}
        onLostPointerCapture={onHoldEnd} onPointerCancel={onHoldEnd}
        onKeyDown={(event) => {
          if (!holdKeys(event) || event.repeat) return;
          event.preventDefault();
          onHoldStart(station);
        }}
        onKeyUp={(event) => { if (holdKeys(event)) onHoldEnd(); }}
        onBlur={onHoldEnd}>按住回位</button>
    </div>
    <div className="station-tile-action-group is-restart" role="group" aria-label="整机">
      <button type="button" className="station-tile-action is-restart" disabled={!guestRestartReady(station) || busy}
        onClick={onRestart}>整机重启</button>
    </div>
  </>;
}

export interface GuestStationsPageProps {
  stations: RobotStation[];
  userName?: string;
  onLogout: () => void;
  message: string;
  onRefresh: () => void;
  busy: boolean;
  holdKey: string;
  onHoldStart: (station: RobotStation) => void;
  onHoldEnd: () => void;
  onOperate: (action: Action, targets: RobotStation[]) => void;
  detail?: RobotStation;
  onOpenDetail: (station: RobotStation) => void;
  onCloseDetail: () => void;
  detailBody: ReactNode;
  operations: { id: string; name: string; action: string; state: string }[];
}

function GuestStationGroups({
  groups, stationByKey, metaByKey, collapsed, onToggleGroup, detail, selected, onToggleSelect,
  busy, holdKey, onHoldStart, onHoldEnd, onOperate, onOpenDetail, onZoom, cardLive, fps, now,
}: {
  groups: Map<string, FleetStation[]>;
  stationByKey: Map<string, RobotStation>;
  metaByKey: Map<string, ReturnType<typeof extractStationMeta>>;
  collapsed: Set<string>;
  onToggleGroup: (id: string) => void;
  detail?: RobotStation;
  selected: string[];
  onToggleSelect: (key: string, checked: boolean) => void;
  busy: boolean;
  holdKey: string;
  onHoldStart: (station: RobotStation) => void;
  onHoldEnd: () => void;
  onOperate: (action: Action, targets: RobotStation[]) => void;
  onOpenDetail: (station: RobotStation) => void;
  onZoom: (station: RobotStation, viewName: CameraView) => void;
  cardLive: boolean;
  fps: CameraFps;
  now: number;
}) {
  return <>
    {[...groups.entries()].map(([id, items]) => (
      <StationGroup
        key={id} name={id} zh
        online={items.filter((item) => stationPhase(item) === "Bound").length} total={items.length}
        alerts={items.filter((item) => metaByKey.get(metaKey(item))!.alertSeverity > 0).length}
        collapsed={collapsed.has(id)} onToggle={() => onToggleGroup(id)}
      >
        <CardGrid items={items} className="is-robot-grid" renderCard={(item) => {
          const station = stationByKey.get(guestStationKey(item))!;
          const key = guestStationKey(station);
          const cameraReport = item.annotations?.["rlark.io/cameras"];
          return <StationCard surface="guest" station={station} node={{ metadata: { name: station.metadata.name } }} labels={item.labels}
            cameraReport={cameraReport} siteDataState={cameraReport ? "ready" : "unavailable"} mediaClient={guestCameraMedia}
            mediaActive={true} nodeUID={station.spec.nodeUID} now={now} zh expanded={detail ? guestStationKey(detail) === key : false}
            chosen={selected.includes(key)} chooseDisabled={!guestSelectable(station)}
            power={{ pending: busy, press: (action: RobotPowerAction) => onOperate(robotPowerAfter(action, robotPowerDesired(item.labels)), [station]) }}
            recheck={idleRecheck} rejoin={idleRejoin} variant="robot" liveEnabled={cardLive && Boolean(cameraReport)} fps={fps}
            onToggle={() => onOpenDetail(station)}
            onChoose={(checked) => onToggleSelect(key, checked)}
            onZoom={(viewName) => onZoom(station, viewName)}
            guestActions={<GuestRobotActions station={station} busy={busy} holdKey={holdKey} onHoldStart={onHoldStart}
              onHoldEnd={onHoldEnd} onRestart={() => onOperate("restart", [station])} />} />;
        }} />
      </StationGroup>
    ))}
  </>;
}

function GuestSelectionBar({ visible, selectedCount, selectedStations, busy, onSelectVisible, onClear, onOperate }: {
  visible: FleetStation[];
  selectedCount: number;
  selectedStations: RobotStation[];
  busy: boolean;
  onSelectVisible: () => void;
  onClear: () => void;
  onOperate: (action: Action, targets: RobotStation[]) => void;
}) {
  return (
    <div className="stations-selection">
      <button type="button" className="secondary-button" disabled={visible.length === 0} onClick={onSelectVisible}>
        {`选中筛选出的 ${visible.filter(guestSelectable).length} 台`}
      </button>
      <button type="button" className="secondary-button" disabled={selectedCount === 0} onClick={onClear}>清空选择</button>
      {(["ready", "powered", "off", "stop"] as const).map((action) => (
        <button key={action} type="button" className="secondary-button"
          disabled={busy || selectedStations.length === 0} onClick={() => onOperate(action, selectedStations)}>
          {actionLabels[action]}
        </button>
      ))}
      <p id="hold-instructions">在机器人旁确认周围安全后按住回位，松开即发出停止请求。</p>
    </div>
  );
}

function GuestOverlays({ zoom, fps, onDismissZoom, detail, onCloseDetail, detailBody }: {
  zoom?: { station: RobotStation; view: CameraView; cell?: CameraCell };
  fps: CameraFps;
  onDismissZoom: () => void;
  detail?: RobotStation;
  onCloseDetail: () => void;
  detailBody: ReactNode;
}) {
  return <>
    {zoom && <CameraPreviewDialog node={zoom.station.metadata.name} namespace={zoom.station.metadata.namespace}
      nodeUID={zoom.station.spec.nodeUID} view={zoom.view} cell={zoom.cell} zh fps={fps} allowWhep={false}
      mediaClient={guestCameraMedia} onDismiss={onDismissZoom} />}
    {detail && <StationDetailDialog labelledBy="guest-station-detail-title" onClose={onCloseDetail}>
      <h2 id="guest-station-detail-title" data-detail-title tabIndex={-1}>{detail.metadata.name}</h2>
      {detailBody}
    </StationDetailDialog>}
  </>;
}

function GuestStationsBody({
  view, data, collapsed, onToggleGroup, detail, selected, onToggleSelect, busy, holdKey,
  onHoldStart, onHoldEnd, onOperate, onOpenDetail, cardLive, fps, now, onZoom,
}: {
  view: FleetViewMode;
  data: ReturnType<typeof computeGuestFleetData>;
  collapsed: Set<string>;
  onToggleGroup: (id: string) => void;
  detail?: RobotStation;
  selected: string[];
  onToggleSelect: (key: string, checked: boolean) => void;
  busy: boolean;
  holdKey: string;
  onHoldStart: (station: RobotStation) => void;
  onHoldEnd: () => void;
  onOperate: (action: Action, targets: RobotStation[]) => void;
  onOpenDetail: (station: RobotStation) => void;
  cardLive: boolean;
  fps: CameraFps;
  now: number;
  onZoom: (zoom: { station: RobotStation; view: CameraView; cell?: CameraCell }) => void;
}) {
  return (
    <section className="stations-groups refreshable-region" aria-label="场站节点">
      {view === "wall" ? <CameraWallView items={data.visible} metaByKey={data.metaByKey} zh fps={fps} page={data.currentWallPage} allowWhep={false}
        liveEnabled={false} mediaClient={guestCameraMedia}
        cellsFor={(item) => guestHeadWallCells(item as RobotStation)}
        onPreview={(item, viewName) => {
          const station = data.stationByKey.get(guestStationKey(item));
          const cell = station && guestHeadWallCells(station).find((entry) => entry.view === viewName);
          if (station) onZoom({ station, view: viewName, cell });
        }} />
        : data.visible.length === 0 ? <div className="stations-state muted">没有匹配的场站节点</div>
        : <GuestStationGroups
            groups={data.groups} stationByKey={data.stationByKey} metaByKey={data.metaByKey}
            collapsed={collapsed} onToggleGroup={onToggleGroup} detail={detail}
            selected={selected} onToggleSelect={onToggleSelect} busy={busy} holdKey={holdKey}
            onHoldStart={onHoldStart} onHoldEnd={onHoldEnd} onOperate={onOperate}
            onOpenDetail={onOpenDetail} cardLive={cardLive} fps={fps} now={now}
            onZoom={(station, viewName) => onZoom({ station, view: viewName, cell: guestPictureCells(station).find((cell) => cell.view === viewName) })}
          />}
    </section>
  );
}

export function GuestStationsPage({
  stations, userName, onLogout, message, onRefresh, busy, holdKey, onHoldStart, onHoldEnd, onOperate, detail, onOpenDetail,
  onCloseDetail, detailBody, operations,
}: GuestStationsPageProps) {
  const [filters, setFilters] = useState<GuestFilterState>(initialFilters);
  const [view, setView] = useState<FleetViewMode>("cards");
  const [cardPageSize, setCardPageSize] = useState(12);
  const [cardPage, setCardPage] = useState(1);
  const [cardLive, setCardLive] = useState(true);
  const [liveStreams, setLiveStreams] = useState<LiveStreamChoice>("all");
  const [fps, setFps] = useState<CameraFps>(DEFAULT_CAMERA_FPS);
  const [wallPage, setWallPage] = useState(1);
  const [collapsed, setCollapsed] = useState(new Set<string>());
  const [selected, setSelected] = useState<string[]>([]);
  const [zoom, setZoom] = useState<{ station: RobotStation; view: CameraView; cell?: CameraCell }>();
  const [now] = useState(Date.now);

  const patchFilter = <K extends keyof GuestFilterState>(key: K, value: GuestFilterState[K]) => {
    setFilters((cur) => ({ ...cur, [key]: value }));
    setCardPage(1);
    setWallPage(1);
  };
  // A robot that can no longer be operated drops out of the selection.
  useEffect(() => {
    const live = new Set(stations.filter(guestSelectable).map(guestStationKey));
    setSelected((keys) => {
      const next = keys.filter((key) => live.has(key));
      return next.length === keys.length ? keys : next;
    });
  }, [stations]);

  const data = useMemo(
    () => computeGuestFleetData(stations, filters, view, cardPage, cardPageSize, wallPage),
    [stations, filters, view, cardPage, cardPageSize, wallPage],
  );
  const selectedStations = stations.filter((s) => guestSelectable(s) && selected.includes(guestStationKey(s)));
  const toggleGroup = (id: string) => {
    setCollapsed((cur) => { const next = new Set(cur); if (next.has(id)) next.delete(id); else next.add(id); return next; });
    setCardPage(1);
  };
  const toggleSelect = (key: string, checked: boolean) =>
    setSelected((keys) => (checked ? [...new Set([...keys, key])] : keys.filter((c) => c !== key)));

  // This entry has no admin shell. The shared main column is the scrollport;
  // #root stays overflow:hidden and would clip the list otherwise.
  return <main className="main-area"><StationsSharedView
    role="guest" zh copy={copy.zh}
    phase={filters.phase} phaseTabs={phaseTabs} phaseCount={(value) => stations.filter((s) => !value || stationPhase(s) === value).length}
    onPhase={(v) => patchFilter("phase", v)}
    view={view} onView={setView} modes={modes}
    cardPageSize={cardPageSize} onCardPageSize={(size) => { setCardPageSize(size); setCardPage(1); }}
    cardLive={cardLive} onCardLive={setCardLive} liveStreams={liveStreams} onLiveStreams={setLiveStreams} fps={fps} onFps={setFps}
    cardPage={data.currentCardPage} cardPages={data.cardPages} onCardPage={setCardPage}
    search={filters.search} onSearch={(v) => patchFilter("search", v)} searchCount={data.visible.length} onRefresh={onRefresh} refreshing={false}
    clusters={data.clusters} clusterID={filters.clusterID} onCluster={(v) => patchFilter("clusterID", v)}
    toolbarExtras={userName && <>
      <span className="stations-guest-user">{userName}</span>
      <button type="button" className="secondary-button" onClick={onLogout}>退出登录</button>
    </>}
    error={message}
    kpis={data.kpis} summaryFilter={filters.summaryFilter}
    onSummaryFilter={(id) => patchFilter("summaryFilter", id === filters.summaryFilter ? "" : id)}
    alertOnly={filters.alertOnly} onAlertOnly={(v) => patchFilter("alertOnly", v)}
    models={data.models} model={filters.model} onModel={(v) => patchFilter("model", v)}
    zones={data.zones} zone={filters.zone} onZone={(v) => patchFilter("zone", v)}
    powerFilter={filters.powerFilter} onPowerFilter={(v) => patchFilter("powerFilter", v)}
    occupancy={filters.occupancy} onOccupancy={(v) => patchFilter("occupancy", v)}
    sort={filters.sort} onSort={(v) => patchFilter("sort", v)}
    wallControls={view === "wall" && <div className="stations-wall-controls">
      <FleetPagination page={data.currentWallPage} pageCount={data.wallPages} zh onPage={setWallPage} />
    </div>}
    selection={view !== "wall" && <GuestSelectionBar
      visible={data.visible} selectedCount={selected.length} selectedStations={selectedStations} busy={busy}
      onSelectVisible={() => setSelected(data.visible.filter(guestSelectable).map(guestStationKey))}
      onClear={() => setSelected([])} onOperate={onOperate}
    />}
    footer={operations.length > 0 && <section aria-label="设备执行结果">
      <h2>设备执行结果</h2>
      <ul>{operations.map((op) => <li key={op.id}>{op.name} · {op.action} · {op.state}</li>)}</ul>
    </section>}
    overlays={<GuestOverlays zoom={zoom} fps={fps} onDismissZoom={() => setZoom(undefined)}
      detail={detail} onCloseDetail={onCloseDetail} detailBody={detailBody} />}
  >
    <GuestStationsBody
      view={view} data={data} collapsed={collapsed} onToggleGroup={toggleGroup} detail={detail}
      selected={selected} onToggleSelect={toggleSelect} busy={busy} holdKey={holdKey}
      onHoldStart={onHoldStart} onHoldEnd={onHoldEnd} onOperate={onOperate}
      onOpenDetail={onOpenDetail} cardLive={cardLive} fps={fps} now={now} onZoom={setZoom}
    />
  </StationsSharedView></main>;
}
