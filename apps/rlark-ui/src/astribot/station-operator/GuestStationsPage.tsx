import { useEffect, useState, type ReactNode } from "react";
import { copy } from "../../i18n";
import { FleetPagination } from "../components/FleetPagination";
import { DEFAULT_CAMERA_FPS, type CameraCell, type CameraView } from "../lib/cameras";
import { robotPowerAfter, robotPowerDesired } from "../lib/robotPower.js";
import { stationPhase } from "../lib/stationDisplay";
import type { FleetStation } from "../lib/stationFleet";
import type { FleetViewMode } from "../lib/stationFleetFilters";
import { CameraPreviewDialog } from "../pages/CameraPreviewDialog";
import { CameraWallView } from "../pages/CameraWallView";
import { StationCard } from "../pages/StationCard";
import { StationDetailDialog } from "../pages/StationDetailDialog";
import type { StationsFilterControl } from "../pages/StationsFleetFilters";
import { CardGrid, StationGroup, StationsSharedView } from "../pages/StationsSharedView";
import {
  actionLabels,
  guestCameraMedia,
  guestHeadWallCells,
  guestHoldReady,
  guestPictureCells,
  guestRestartReady,
  guestSelectable,
  guestStationKey,
  type Action,
  type GuestStation,
  type RobotStation,
} from "./client";
import { useGuestFleet } from "./useGuestFleet";

const phaseTabs = [
  { value: "", label: "全部" },
  { value: "Bound", label: "在线" },
  { value: "Offline", label: "离线" },
  { value: "Conflict", label: "冲突" },
];
const modes: [FleetViewMode, string][] = [["cards", "卡片"], ["wall", "监控墙"]];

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

type GuestFleet = ReturnType<typeof useGuestFleet>;

// What a robot's card shows of the page's state and does to it.
type GuestCardControls = Pick<GuestStationsPageProps,
  "detail" | "busy" | "holdKey" | "onHoldStart" | "onHoldEnd" | "onOperate" | "onOpenDetail"
> & {
  selected: string[];
  onToggleSelect: (key: string, checked: boolean) => void;
  onZoom: (zoom: GuestZoom) => void;
};

interface GuestZoom {
  station: FleetStation;
  view: CameraView;
  cell?: CameraCell;
}

// The hold button reports press and release for pointer, Space and Enter; restart is one press.
function GuestRobotActions({ station, controls }: { station: RobotStation; controls: GuestCardControls }) {
  const { busy, holdKey, onHoldStart, onHoldEnd, onOperate } = controls;
  const key = guestStationKey(station);
  const heldElsewhere = holdKey !== "" && holdKey !== key;
  const holdKeys = (event: { key: string }) => event.key === " " || event.key === "Enter";
  return <>
    <div className="station-tile-action-group is-pose" role="group" aria-label="回位">
      <button type="button" className="station-tile-action station-operator-hold"
        disabled={!guestHoldReady(station) || busy || heldElsewhere}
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
        onClick={() => onOperate("restart", [station])}>整机重启</button>
    </div>
  </>;
}

function GuestStationCard({ station, controls }: { station: GuestStation; controls: GuestCardControls }) {
  const { detail, busy, selected, onOperate, onToggleSelect, onZoom } = controls;
  const key = guestStationKey(station);
  return <StationCard variant="robot" zh station={station} node={{ metadata: { name: station.metadata.name } }}
    labels={station.labels} liveEnabled={false} fps={DEFAULT_CAMERA_FPS}
    expanded={detail !== undefined && guestStationKey(detail) === key}
    chosen={selected.includes(key)}
    power={{ pending: busy, press: (action) => onOperate(robotPowerAfter(action, robotPowerDesired(station.labels)), [station]) }}
    onToggle={() => controls.onOpenDetail(station)}
    onChoose={(checked) => onToggleSelect(key, checked)}
    onZoom={(view) => onZoom({ station, view, cell: guestPictureCells(station).find((cell) => cell.view === view) })}
    guest={{
      actions: <GuestRobotActions station={station} controls={controls} />,
      chooseDisabled: !guestSelectable(station),
      mediaClient: guestCameraMedia,
      nodeUID: station.spec.nodeUID,
    }} />;
}

function GuestStationGroups({ fleet, collapsed, onToggleGroup, controls }: {
  fleet: GuestFleet;
  collapsed: Set<string>;
  onToggleGroup: (id: string) => void;
  controls: GuestCardControls;
}) {
  return <>
    {[...fleet.groups].map(([id, items]) => (
      <StationGroup
        key={id} name={id} zh
        online={items.filter((item) => stationPhase(item) === "Bound").length} total={items.length}
        alerts={items.filter((item) => fleet.metaOf(item).alertSeverity > 0).length}
        collapsed={collapsed.has(id)} onToggle={() => onToggleGroup(id)}
      >
        <CardGrid items={items} className="is-robot-grid"
          renderCard={(station) => <GuestStationCard station={station} controls={controls} />} />
      </StationGroup>
    ))}
  </>;
}

function GuestSelectionBar({ visible, selectedCount, selectedStations, busy, onSelectVisible, onClear, onOperate }: {
  visible: GuestStation[];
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

// The chosen robots; one that can no longer be operated drops out.
function useGuestSelection(stations: RobotStation[]) {
  const [selected, setSelected] = useState<string[]>([]);
  useEffect(() => {
    const live = new Set(stations.filter(guestSelectable).map(guestStationKey));
    setSelected((keys) => (keys.every((key) => live.has(key)) ? keys : keys.filter((key) => live.has(key))));
  }, [stations]);
  const toggle = (key: string, checked: boolean) =>
    setSelected((keys) => (checked ? [...new Set([...keys, key])] : keys.filter((other) => other !== key)));
  return {
    selected, setSelected, toggle,
    stations: stations.filter((station) => guestSelectable(station) && selected.includes(guestStationKey(station))),
  };
}

const phaseControl = (stations: RobotStation[], { filters, filter }: GuestFleet) => ({
  value: filters.phase,
  tabs: phaseTabs,
  count: (value: string) => stations.filter((station) => !value || stationPhase(station) === value).length,
  onChange: (phase: string) => filter({ phase }),
});

const viewControl = ({ view, setView, cards }: GuestFleet) => ({
  mode: view,
  onChange: setView,
  modes,
  cardPageSize: cards.size,
  onCardPageSize: cards.setSize,
  cardPage: cards.page,
  cardPages: cards.pages,
  onCardPage: cards.setPage,
});

const filterControl = ({ kpis, view, wall, filters, filter }: GuestFleet): StationsFilterControl => ({
  kpis,
  summary: filters.summaryFilter,
  onSummary: (id) => filter({ summaryFilter: id === filters.summaryFilter ? "" : id }),
  alertOnly: filters.alertOnly,
  onAlertOnly: (alertOnly) => filter({ alertOnly }),
  power: filters.powerFilter,
  onPower: (powerFilter) => filter({ powerFilter }),
  sort: filters.sort,
  onSort: (sort) => filter({ sort }),
  wallControls: view === "wall" && <div className="stations-wall-controls">
    <FleetPagination page={wall.page} pageCount={wall.pages} zh onPage={wall.setPage} />
  </div>,
});

const toolbarControl = (
  { visible, clusters, filters, filter }: GuestFleet,
  { userName, onRefresh, onLogout }: Pick<GuestStationsPageProps, "userName" | "onRefresh" | "onLogout">,
) => ({
  search: filters.search,
  onSearch: (search: string) => filter({ search }),
  searchCount: visible.length,
  onRefresh,
  refreshing: false,
  clusters,
  clusterID: filters.clusterID,
  onCluster: (clusterID: string) => filter({ clusterID }),
  extras: userName && <>
    <span className="stations-guest-user">{userName}</span>
    <button type="button" className="secondary-button" onClick={onLogout}>退出登录</button>
  </>,
});

function GuestOverlays({ zoom, detail, detailBody, onCloseZoom, onCloseDetail }: Pick<GuestStationsPageProps,
  "detail" | "detailBody" | "onCloseDetail"
> & { zoom?: GuestZoom; onCloseZoom: () => void }) {
  return <>
    {zoom && <CameraPreviewDialog node={zoom.station.metadata.name} namespace={zoom.station.metadata.namespace}
      nodeUID={zoom.station.spec.nodeUID} view={zoom.view} cell={zoom.cell} zh fps={DEFAULT_CAMERA_FPS} allowWhep={false}
      mediaClient={guestCameraMedia} onDismiss={onCloseZoom} />}
    {detail && <StationDetailDialog labelledBy="guest-station-detail-title" covered={Boolean(zoom)} onClose={onCloseDetail}>
      <h2 id="guest-station-detail-title" data-detail-title tabIndex={-1}>{detail.metadata.name}</h2>
      {detailBody}
    </StationDetailDialog>}
  </>;
}

export function GuestStationsPage({
  stations, userName, onLogout, message, onRefresh, onCloseDetail, detailBody, operations, ...robotControls
}: GuestStationsPageProps) {
  const { detail, busy, onOperate } = robotControls;
  const fleet = useGuestFleet(stations);
  const selection = useGuestSelection(stations);
  const [collapsed, setCollapsed] = useState(new Set<string>());
  const [zoom, setZoom] = useState<GuestZoom>();
  const { visible } = fleet;

  const toggleGroup = (id: string) => {
    setCollapsed((current) => (current.has(id) ? new Set([...current].filter((other) => other !== id)) : new Set([...current, id])));
    fleet.cards.setPage(1);
  };
  const listing = () => {
    if (fleet.view === "wall") return <CameraWallView items={visible} metaByKey={fleet.metaByKey} zh
      fps={DEFAULT_CAMERA_FPS} page={fleet.wall.page} allowWhep={false} liveEnabled={false}
      mediaClient={guestCameraMedia} cellsFor={guestHeadWallCells}
      onPreview={(station, view) =>
        setZoom({ station, view, cell: guestHeadWallCells(station).find((cell) => cell.view === view) })} />;
    if (visible.length === 0) return <div className="stations-state muted">没有匹配的场站节点</div>;
    return <GuestStationGroups fleet={fleet} collapsed={collapsed} onToggleGroup={toggleGroup}
      controls={{ ...robotControls, selected: selection.selected, onToggleSelect: selection.toggle, onZoom: setZoom }} />;
  };

  // This entry has no admin shell. The shared main column is the scrollport;
  // #root stays overflow:hidden and would clip the list otherwise.
  return <main className="main-area"><StationsSharedView
    zh copy={copy.zh}
    phase={phaseControl(stations, fleet)}
    view={viewControl(fleet)}
    toolbar={toolbarControl(fleet, { userName, onRefresh, onLogout })}
    error={message}
    filters={filterControl(fleet)}
    selection={fleet.view !== "wall" && <GuestSelectionBar
      visible={visible} selectedCount={selection.selected.length} selectedStations={selection.stations} busy={busy}
      onSelectVisible={() => selection.setSelected(visible.filter(guestSelectable).map(guestStationKey))}
      onClear={() => selection.setSelected([])} onOperate={onOperate}
    />}
    footer={operations.length > 0 && <section aria-label="设备执行结果">
      <h2>设备执行结果</h2>
      <ul>{operations.map((op) => <li key={op.id}>{op.name} · {op.action} · {op.state}</li>)}</ul>
    </section>}
    overlays={<GuestOverlays zoom={zoom} detail={detail} detailBody={detailBody}
      onCloseZoom={() => setZoom(undefined)} onCloseDetail={onCloseDetail} />}
  >
    <section className="stations-groups refreshable-region" aria-label="场站节点">
      {listing()}
    </section>
  </StationsSharedView></main>;
}
