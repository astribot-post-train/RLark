import { useEffect, useState, type ReactNode } from "react";
import { copy } from "../../i18n";
import { FleetPagination } from "../components/FleetPagination";
import { DEFAULT_CAMERA_FPS } from "../lib/cameraRequests";
import { stationPhase } from "../lib/stationDisplay";
import type { FleetViewMode } from "../lib/stationFleetFilters";
import { CameraPreviewDialog } from "../pages/CameraPreviewDialog";
import { CameraWallView } from "../pages/CameraWallView";
import { StationDetailDialog } from "../pages/StationDetailDialog";
import type { StationsFilterControl } from "../pages/StationsFleetFilters";
import { StationsSharedView } from "../pages/StationsSharedView";
import { guestCameraMedia } from "./client";
import { guestHeadWallCells, guestSelectable, guestStationKey, type GuestStation, type RobotStation } from "./guestStation";
import { GuestStationGroups, type GuestRobotControls, type GuestZoom } from "./GuestStationCards";
import { actionLabels, type Action } from "./operatorActions";
import { useGuestFleet, type GuestFleet } from "./useGuestFleet";

const phaseTabs = [
  { value: "", label: "全部" },
  { value: "Bound", label: "在线" },
  { value: "Offline", label: "离线" },
  { value: "Conflict", label: "冲突" },
];
const modes: [FleetViewMode, string][] = [["cards", "卡片"], ["wall", "监控墙"]];

export interface GuestStationsPageProps extends GuestRobotControls {
  stations: RobotStation[];
  userName?: string;
  onLogout: () => void;
  message: string;
  onRefresh: () => void;
  onCloseDetail: () => void;
  detailBody: ReactNode;
  operations: { id: string; name: string; action: string; state: string }[];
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

function OperationResults({ operations }: Pick<GuestStationsPageProps, "operations">) {
  return (
    <section aria-label="设备执行结果">
      <h2>设备执行结果</h2>
      <ul>{operations.map((op) => <li key={op.id}>{op.name} · {op.action} · {op.state}</li>)}</ul>
    </section>
  );
}

export function GuestStationsPage({
  stations, userName, onLogout, message, onRefresh, onCloseDetail, detailBody, operations, ...robotControls
}: GuestStationsPageProps) {
  const { detail, busy, onOperate } = robotControls;
  const fleet = useGuestFleet(stations);
  const selection = useGuestSelection(stations);
  const [zoom, setZoom] = useState<GuestZoom>();
  const { visible } = fleet;

  const listing = () => {
    if (fleet.view === "wall") return <CameraWallView items={visible} metaByKey={fleet.metaByKey} zh
      fps={DEFAULT_CAMERA_FPS} page={fleet.wall.page} allowWhep={false} liveEnabled={false}
      mediaClient={guestCameraMedia} cellsFor={guestHeadWallCells}
      onPreview={(station, view) =>
        setZoom({ station, view, cell: guestHeadWallCells(station).find((cell) => cell.view === view) })} />;
    if (visible.length === 0) return <div className="stations-state muted">没有匹配的场站节点</div>;
    return <GuestStationGroups fleet={fleet}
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
    footer={operations.length > 0 && <OperationResults operations={operations} />}
    overlays={<GuestOverlays zoom={zoom} detail={detail} detailBody={detailBody}
      onCloseZoom={() => setZoom(undefined)} onCloseDetail={onCloseDetail} />}
  >
    <section className="stations-groups refreshable-region" aria-label="场站节点">
      {listing()}
    </section>
  </StationsSharedView></main>;
}
