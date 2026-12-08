import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import "../../styles.css";
import "../styles.css";
// The frame, toolbar and cards come from the administrator's station page; this entry renders them directly.
import "../pages/Stations.css";
import "../pages/StationsCards.css";
import { copy } from "../../i18n";
import type { StationItem } from "../api";
import { confirmInPage } from "../components/ConfirmDialog";
import { cameraCells, DEFAULT_CAMERA_FPS, publishedCameras, type CameraCell, type CameraFps, type CameraMediaClient, type CameraView } from "../lib/cameras";
import type { LiveStreamChoice } from "../lib/cameraLiveSettings";
import { robotPowerAfter, robotPowerDesired, type RobotPowerAction } from "../lib/siteNodeDisplay";
import { stationPhase } from "../lib/stationDisplay";
import {
  computeFleetSummary, extractStationMeta, filterAndSortFleetItems,
  type FleetOccupancyFilter, type FleetPowerFilter, type FleetSortKey, type FleetStation, type FleetViewMode, type StationFleetMeta,
} from "../lib/stationFleet";
import { CameraPreviewDialog } from "../pages/CameraPreviewDialog";
import { CameraWallView, FleetPagination, WALL_PAGE_SIZE } from "../pages/CameraWallView";
import { StationCard } from "../pages/StationCard";
import { StationDetailDialog } from "../pages/StationDetailDialog";
import { CardGrid, StationGroup, StationsSharedView, type SummaryFilter } from "../pages/StationsSharedView";
import { withWebBase } from "../../webBase";

// The robot operator's (guest) page: the administrator's site-node frame and cards, limited to power, driver, a
// held home and a whole-machine restart. Every request goes through an allowlist of what the role may call.

type RobotStation = StationItem & {
  spec: StationItem["spec"] & { clusterID: string };
  status?: { node?: { state?: string; powerState?: string; controlsReady?: boolean; holdReady?: boolean; restartReady?: boolean } };
};
type Session = { role: string; token: string; user: { username: string } };
type Action = "ready" | "powered" | "off" | "stop" | "restart";
type Receipt = { status: number };
type TargetRequest = { cluster_id: string; name: string; node_uid: string; request_id: string };
type TrackedOperation = { target: TargetRequest; action: string; state: string };

const POWER_STATES = new Set(["off", "powered", "ready", "estop", "fault", "unknown"]);
const READ = new Set(["GET", "HEAD"]);
const base = "/api/v1/rlinf.io/v1alpha1";

// The only calls this page makes; anything else is refused before it leaves the browser.
function isGuestAllowedRequest(method: string, path: string): boolean {
  const verb = method.toUpperCase();
  const url = path.split("?")[0].replace(/\/+$/, "") || "/";
  const read = READ.has(verb);
  return (url === "/api/iam/session" && read)
    || (/^\/api\/iam\/logout$/.test(url) && verb === "POST")
    || (url === "/api/v1/station/stations" && read)
    || (/^\/api\/v1\/station\/stations\/[^/]+\/(body-state|operations\/[^/]+)$/.test(url) && read)
    || (/^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/[^/]+\/cameras(\/[^/]+(\/stream)?)?$/.test(url) && read)
    || (/^\/api\/v1\/rlinf\.io\/v1alpha1\/robots\/power$/.test(url) && verb === "PUT")
    || (/^\/api\/v1\/rlinf\.io\/v1alpha1\/robots\/pose$/.test(url) && verb === "POST")
    || (/^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/[^/]+\/machine-restart$/.test(url) && verb === "POST");
}

async function guestFetch(path: string, options: RequestInit = {}) {
  const method = options.method ?? "GET";
  if (!isGuestAllowedRequest(method, path)) throw new Error(`请求不在操作员白名单内（${method} ${path}）`);
  return fetch(withWebBase(path), {
    ...options,
    cache: "no-store",
    credentials: "same-origin",
  });
}

async function guestMediaRequest(path: string, init?: RequestInit) {
  const response = await guestFetch(path, init);
  if (!response.ok) throw new Error(`请求失败（${response.status}）`);
  return response;
}

const guestCameraMedia: CameraMediaClient = {
  request: guestMediaRequest,
  requestJson: async <T,>(path: string, init?: RequestInit) => (await guestMediaRequest(path, init)).json() as Promise<T>,
};

// The station's published camera report, when it is one the card can read.
function guestCameraReport(station: RobotStation): string | undefined {
  const raw = (station.metadata as { annotations?: Record<string, string> }).annotations?.["rlark.io/cameras"];
  if (!raw) return undefined;
  try {
    const parsed = JSON.parse(raw);
    return parsed?.cameras && typeof parsed.cameras === "object" && !Array.isArray(parsed.cameras) ? raw : undefined;
  } catch {
    return undefined;
  }
}

function guestStationKey(station: StationItem): string {
  return JSON.stringify([station.spec.clusterID, station.metadata.name, station.spec.nodeUID]);
}

// The labels a card reads, made from what the station API reports instead of the Node the guest cannot read.
function guestLabels(station: RobotStation): Record<string, string> {
  const labels: Record<string, string> = { "rlark.io/node-category": "robot" };
  const state = station.status?.node?.powerState;
  if (!state || !POWER_STATES.has(state)) return labels;
  labels["rlark.io/power-state"] = state;
  if (state === "off" || state === "powered" || state === "ready") labels["rlark.io/power-desired"] = state;
  return labels;
}

const bound = (station: StationItem) => (station as RobotStation).status?.node?.state === "Bound";
const guestSelectable = (station: StationItem) => bound(station) && (station as RobotStation).status?.node?.controlsReady === true;
const guestHoldReady = (station: RobotStation) => bound(station) && station.status?.node?.holdReady === true;
const guestRestartReady = (station: RobotStation) => bound(station) && station.status?.node?.restartReady === true;

function matchesSummaryFilter(meta: StationFleetMeta, phase: string, filter: SummaryFilter): boolean {
  switch (filter) {
    case "allClear": return meta.allClear;
    case "alerts": return meta.alertSeverity > 0;
    case "driver": return meta.driverReady;
    case "powered": return meta.powerBucket === "powered";
    case "off": return meta.powerBucket === "off";
    case "home": return meta.home;
    case "notHome": return meta.notHome;
    case "calling": return meta.calling;
    case "camera": return meta.cameraFault;
    case "occupied": return meta.occupied;
    case "free": return Boolean(meta.model) && !meta.occupied;
    case "offline": return phase === "Offline";
    default: return true;
  }
}

// The wall shows the head camera alone; a robot that is not bound shows its tile without asking for a frame.
function guestHeadWallCells(station: RobotStation): CameraCell[] {
  const raw = guestCameraReport(station);
  const head = raw ? cameraCells(publishedCameras(raw), true, true).find((cell) => cell.view === "head") : undefined;
  if (head && head.present !== false && bound(station)) return [head];
  return [{
    view: "head",
    name: "头部",
    present: raw ? head?.present : true,
    badge: head?.badge ?? "头部相机",
    tone: head?.tone ?? "stopped",
    age: head?.age ?? "—",
    frames: !raw && bound(station),
    note: head?.note,
    advice: head?.advice,
  }];
}

function asFleet(station: RobotStation, allowCameraFetch: boolean): FleetStation {
  const report = allowCameraFetch ? guestCameraReport(station) : undefined;
  return {
    ...station,
    clusterID: station.spec.clusterID,
    clusterName: station.spec.clusterID,
    labels: guestLabels(station),
    annotations: report ? { "rlark.io/cameras": report } : undefined,
  };
}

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

function GuestStationsPage({
  stations, userName, onLogout, message, onRefresh, busy, holdKey, onHoldStart, onHoldEnd, onOperate, detail, onOpenDetail,
  onCloseDetail, detailBody, operations, allowCameraFetch,
}: {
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
  // False on a page without real devices: no picture is ever asked for.
  allowCameraFetch: boolean;
}) {
  const [search, setSearch] = useState("");
  const [clusterID, setClusterID] = useState("");
  const [phase, setPhase] = useState("");
  const [summaryFilter, setSummaryFilter] = useState<SummaryFilter>("");
  const [alertOnly, setAlertOnly] = useState(false);
  const [model, setModel] = useState("");
  const [zone, setZone] = useState("");
  const [powerFilter, setPowerFilter] = useState<FleetPowerFilter>("all");
  const [occupancy, setOccupancy] = useState<FleetOccupancyFilter>("all");
  const [sort, setSort] = useState<FleetSortKey>("name");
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

  const fleet = useMemo(() => stations.map((station) => asFleet(station, allowCameraFetch)), [stations, allowCameraFetch]);
  const stationByKey = useMemo(() => new Map(stations.map((station) => [guestStationKey(station), station])), [stations]);
  const metaByKey = useMemo(() => new Map(fleet.map((item) => [metaKey(item), extractStationMeta(item)])), [fleet]);
  const clusters = useMemo(() => [...new Map(stations.filter((station) => station.spec.clusterID).map((station) =>
    [station.spec.clusterID, { id: station.spec.clusterID, name: station.spec.clusterID, agentNamespace: station.metadata.namespace || station.spec.clusterID }])).values()], [stations]);
  const metrics = useMemo(() => computeFleetSummary(fleet), [fleet]);
  const visible = useMemo(() => filterAndSortFleetItems(fleet, { q: search, cluster: clusterID, model, zone, power: powerFilter, occupancy, alertOnly, sort })
    .filter((item) => {
      const itemPhase = stationPhase(item);
      if (phase && itemPhase !== phase) return false;
      const meta = metaByKey.get(metaKey(item));
      return meta ? matchesSummaryFilter(meta, itemPhase, summaryFilter) : true;
    }), [fleet, metaByKey, search, clusterID, model, zone, powerFilter, occupancy, alertOnly, sort, phase, summaryFilter]);

  useEffect(() => {
    setCardPage(1);
    setWallPage(1);
  }, [phase, search, model, zone, powerFilter, occupancy, alertOnly, sort, clusterID, summaryFilter]);
  // A robot that can no longer be operated drops out of the selection.
  useEffect(() => {
    const live = new Set(stations.filter(guestSelectable).map(guestStationKey));
    setSelected((keys) => {
      const next = keys.filter((key) => live.has(key));
      return next.length === keys.length ? keys : next;
    });
  }, [stations]);

  const metas = [...metaByKey.values()];
  const models = [...new Set(metas.map((item) => item.model).filter(Boolean))].sort();
  const zones = [...new Set(metas.map((item) => item.zone).filter(Boolean))].sort();
  const cardPages = Math.max(1, Math.ceil(visible.length / cardPageSize));
  const currentCardPage = Math.min(cardPage, cardPages);
  const pageItems = visible.slice((currentCardPage - 1) * cardPageSize, currentCardPage * cardPageSize);
  const wallPages = Math.max(1, Math.ceil(visible.length / WALL_PAGE_SIZE));
  const currentWallPage = Math.min(wallPage, wallPages);
  const selectedStations = stations.filter((station) => guestSelectable(station) && selected.includes(guestStationKey(station)));
  const kpis: { id: SummaryFilter; label: string; count: number }[] = [
    { id: "", label: "机器人总数", count: metrics.robots },
    { id: "allClear", label: "完全正常", count: [...metaByKey.values()].filter((meta) => meta.allClear).length },
    { id: "alerts", label: "需关注异常", count: metrics.alerts },
    { id: "driver", label: "驱动就绪", count: metrics.driverReady },
    { id: "powered", label: "未启动驱动", count: metas.filter((item) => item.powerBucket === "powered").length },
    { id: "off", label: "未上电", count: metas.filter((item) => item.powerBucket === "off").length },
    { id: "offline", label: "离线", count: metrics.byPhase.Offline ?? 0 },
  ];
  const groups = new Map<string, FleetStation[]>();
  for (const item of view === "cards" ? pageItems : visible) {
    const id = item.clusterID || item.metadata.namespace;
    groups.set(id, [...(groups.get(id) ?? []), item]);
  }
  // Without real devices a cell never claims a frame, so nothing asks for one.
  const quiet = (cell: CameraCell): CameraCell => allowCameraFetch ? cell : { ...cell, frames: false };

  // This entry has no admin shell. The shared main column is the scrollport;
  // #root stays overflow:hidden and would clip the list otherwise.
  return (
    <main className="main-area">
      <StationsSharedView
        role="guest" zh copy={copy.zh}
        phase={phase} phaseTabs={phaseTabs} phaseCount={(value) => stations.filter((station) => !value || stationPhase(station) === value).length} onPhase={setPhase}
        view={view} onView={setView} modes={modes}
        cardPageSize={cardPageSize} onCardPageSize={(size) => { setCardPageSize(size); setCardPage(1); }}
        cardLive={cardLive} onCardLive={setCardLive} liveStreams={liveStreams} onLiveStreams={setLiveStreams} fps={fps} onFps={setFps}
        cardPage={currentCardPage} cardPages={cardPages} onCardPage={setCardPage}
        search={search} onSearch={setSearch} searchCount={visible.length} onRefresh={onRefresh} refreshing={false}
        clusters={clusters} clusterID={clusterID} onCluster={setClusterID}
        toolbarExtras={userName && <>
          <span className="stations-guest-user">{userName}</span>
          <button type="button" className="secondary-button" onClick={onLogout}>退出登录</button>
        </>}
        error={message}
        kpis={kpis} summaryFilter={summaryFilter} onSummaryFilter={(id) => setSummaryFilter(id === summaryFilter ? "" : id)}
        alertOnly={alertOnly} onAlertOnly={setAlertOnly}
        models={models} model={model} onModel={setModel} zones={zones} zone={zone} onZone={setZone}
        powerFilter={powerFilter} onPowerFilter={setPowerFilter} occupancy={occupancy} onOccupancy={setOccupancy} sort={sort} onSort={setSort}
        wallControls={view === "wall" && <div className="stations-wall-controls">
          <FleetPagination page={currentWallPage} pageCount={wallPages} zh onPage={setWallPage} />
        </div>}
        selection={view !== "wall" && <div className="stations-selection">
          <button type="button" className="secondary-button" disabled={visible.length === 0}
            onClick={() => setSelected(visible.filter(guestSelectable).map(guestStationKey))}>
            {`选中筛选出的 ${visible.filter(guestSelectable).length} 台`}
          </button>
          <button type="button" className="secondary-button" disabled={selected.length === 0} onClick={() => setSelected([])}>清空选择</button>
          {(["ready", "powered", "off", "stop"] as const).map((action) => <button key={action} type="button" className="secondary-button"
            disabled={busy || selectedStations.length === 0} onClick={() => onOperate(action, selectedStations)}>{actionLabels[action]}</button>)}
          <p id="hold-instructions">在机器人旁确认周围安全后按住回位，松开即发出停止请求。</p>
        </div>}
        footer={operations.length > 0 && <section aria-label="设备执行结果">
          <h2>设备执行结果</h2>
          <ul>{operations.map((operation) => <li key={operation.id}>{operation.name} · {operation.action} · {operation.state}</li>)}</ul>
        </section>}
        overlays={<>
          {zoom && allowCameraFetch && <CameraPreviewDialog node={zoom.station.metadata.name} namespace={zoom.station.metadata.namespace}
            nodeUID={zoom.station.spec.nodeUID} view={zoom.view} cell={zoom.cell} zh fps={fps} allowWhep={false}
            mediaClient={guestCameraMedia} onDismiss={() => setZoom(undefined)} />}
          {zoom && !allowCameraFetch && <StationDetailDialog labelledBy="guest-camera-quiet-title" onClose={() => setZoom(undefined)}>
            <h2 id="guest-camera-quiet-title" data-detail-title tabIndex={-1}>{zoom.station.metadata.name} 相机</h2>
            <p>无真实设备，未请求相机画面。</p>
          </StationDetailDialog>}
          {detail && <StationDetailDialog labelledBy="guest-station-detail-title" onClose={onCloseDetail}>
            <h2 id="guest-station-detail-title" data-detail-title tabIndex={-1}>{detail.metadata.name}</h2>
            {detailBody}
          </StationDetailDialog>}
        </>}
      >
        <section className="stations-groups refreshable-region" aria-label="场站节点">
          {view === "wall" ? <CameraWallView items={visible} metaByKey={metaByKey} zh fps={fps} page={currentWallPage} allowWhep={false}
            mediaClient={guestCameraMedia}
            cellsFor={(item) => guestHeadWallCells(item as RobotStation).map(quiet)}
            onPreview={(item, viewName) => {
              const station = stationByKey.get(guestStationKey(item));
              const cell = station && guestHeadWallCells(station).find((entry) => entry.view === viewName);
              if (station) setZoom({ station, view: viewName, cell: cell && quiet(cell) });
            }} />
            : visible.length === 0 ? <div className="stations-state muted">没有匹配的场站节点</div>
            : [...groups.entries()].map(([id, items]) => <StationGroup key={id} name={id} zh
              online={items.filter((item) => stationPhase(item) === "Bound").length} total={items.length}
              alerts={items.filter((item) => (metaByKey.get(metaKey(item))?.alertSeverity ?? 0) > 0).length}
              collapsed={collapsed.has(id)}
              onToggle={() => {
                setCollapsed((current) => {
                  const next = new Set(current);
                  if (next.has(id)) next.delete(id);
                  else next.add(id);
                  return next;
                });
                setCardPage(1);
              }}>
              <CardGrid items={items} className="is-robot-grid" renderCard={(item) => {
                const station = stationByKey.get(guestStationKey(item))!;
                const key = guestStationKey(station);
                const labels = guestLabels(station);
                const cameraReport = allowCameraFetch ? guestCameraReport(station) : undefined;
                return <StationCard surface="guest" station={station} node={{ metadata: { name: station.metadata.name } }} labels={labels}
                  cameraReport={cameraReport} siteDataState={cameraReport ? "ready" : "unavailable"} mediaClient={guestCameraMedia}
                  nodeUID={station.spec.nodeUID} now={now} zh expanded={detail ? guestStationKey(detail) === key : false}
                  chosen={selected.includes(key)} chooseDisabled={!guestSelectable(station)}
                  power={{ pending: busy, press: (action: RobotPowerAction) => onOperate(robotPowerAfter(action, robotPowerDesired(labels)), [station]) }}
                  recheck={idleRecheck} rejoin={idleRejoin} variant="robot" liveEnabled={cardLive && Boolean(cameraReport)} fps={fps}
                  onToggle={() => onOpenDetail(station)}
                  onChoose={(checked) => setSelected((keys) => checked ? [...new Set([...keys, key])] : keys.filter((candidate) => candidate !== key))}
                  onZoom={(viewName) => {
                    const raw = allowCameraFetch ? guestCameraReport(station) : undefined;
                    setZoom({ station, view: viewName, cell: cameraCells(publishedCameras(raw), true, Boolean(raw)).find((cell) => cell.view === viewName) });
                  }}
                  guestActions={<>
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
                          if ((event.key === " " || event.key === "Enter") && !event.repeat) {
                            event.preventDefault();
                            onHoldStart(station);
                          }
                        }}
                        onKeyUp={(event) => { if (event.key === " " || event.key === "Enter") onHoldEnd(); }}
                        onBlur={onHoldEnd}>按住回位</button>
                    </div>
                    <div className="station-tile-action-group is-restart" role="group" aria-label="整机">
                      <button type="button" className="station-tile-action is-restart" disabled={!guestRestartReady(station) || busy}
                        onClick={() => onOperate("restart", [station])}>整机重启</button>
                    </div>
                  </>} />;
              }} />
            </StationGroup>)}
        </section>
      </StationsSharedView>
    </main>
  );
}

const finalStates = new Set(["completed", "stopped", "failed", "refused", "expired", "target-changed", "observation-timeout"]);
const statusText: Record<string, string> = {
  queued: "已入队",
  delivered: "已派发，等待设备反馈",
  moving: "回位中",
  stopping: "正在停止",
  completed: "设备已确认完成",
  stopped: "设备已停止",
  failed: "设备执行失败",
  refused: "设备拒绝",
  expired: "指令已过期",
  "target-changed": "节点已更换或离线",
  "observation-timeout": "未收到设备结果",
};
const actionLabels: Record<Action, string> = {
  ready: "上电并启动驱动",
  powered: "保持上电并关闭驱动",
  off: "关闭驱动并下电",
  stop: "停止回位",
  restart: "整机重启",
};

function commandID(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

async function readJSON<T>(path: string, options: RequestInit = {}): Promise<T> {
  const response = await guestFetch(path, options);
  if (response.status === 401) {
    window.location.replace(withWebBase("/login"));
    throw new Error("会话已失效");
  }
  if (!response.ok) throw new Error(`请求失败（${response.status}）`);
  return response.json() as Promise<T>;
}

async function loadStations(signal: AbortSignal): Promise<RobotStation[]> {
  const items: RobotStation[] = [];
  const visited = new Set<string>();
  let next: string | undefined;
  do {
    const query = new URLSearchParams({ limit: "100" });
    if (next) query.set("continue", next);
    const page = await readJSON<{ items: RobotStation[]; continue?: string }>(`/api/v1/station/stations?${query}`, { signal });
    items.push(...page.items);
    next = page.continue;
    if (next && visited.has(next)) throw new Error("场站分页游标重复");
    if (next) visited.add(next);
  } while (next);
  return items;
}

function requestTarget(target: RobotStation, id: string): TargetRequest {
  return { cluster_id: target.spec.clusterID, name: target.metadata.name, node_uid: target.spec.nodeUID, request_id: id };
}

function StationOperator() {
  const [session, setSession] = useState<Session>();
  const [message, setMessage] = useState("正在确认登录状态…");
  const [stations, setStations] = useState<RobotStation[]>([]);
  const [operations, setOperations] = useState<TrackedOperation[]>([]);
  const [holdTarget, setHoldTarget] = useState("");
  const releaseHold = useRef<() => void>(() => {});
  const holdActive = useRef(false);
  const [busy, setBusy] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const [detail, setDetail] = useState<RobotStation>();
  const [bodyState, setBodyState] = useState<unknown>();
  const requests = useRef(new Map<string, string>());
  const inFlight = useRef(false);

  useEffect(() => {
    const controller = new AbortController();
    void readJSON<Session>("/api/iam/session", { signal: controller.signal })
      .then((current) => {
        if (current.role !== "robot-operator" || !current.token) {
          setMessage("该会话不具备机器人操作员权限");
          return;
        }
        setSession(current);
        setMessage("");
      })
      .catch((error: Error) => {
        if (!controller.signal.aborted) setMessage(error.message);
      });
    return () => controller.abort();
  }, []);

  useEffect(() => {
    if (!session) return;
    const controller = new AbortController();
    void loadStations(controller.signal)
      .then((items) => {
        setStations(items);
        setMessage("");
      })
      .catch((error: Error) => {
        if (!controller.signal.aborted) setMessage(error.message);
      });
    return () => controller.abort();
  }, [session, refresh]);

  useEffect(() => {
    if (!detail || !session) return;
    const controller = new AbortController();
    const query = new URLSearchParams({ cluster_id: detail.spec.clusterID, node_uid: detail.spec.nodeUID });
    void readJSON(`/api/v1/station/stations/${encodeURIComponent(detail.metadata.name)}/body-state?${query}`, { signal: controller.signal })
      .then(setBodyState)
      .catch((error: Error) => {
        if (!controller.signal.aborted) setMessage(error.message);
      });
    return () => controller.abort();
  }, [detail, session]);

  // A held home ends whenever the operator could have let go: the window loses focus, the page hides or a pointer
  // is released anywhere.
  useEffect(() => {
    const release = () => releaseHold.current();
    const hidden = () => {
      if (document.hidden) release();
    };
    window.addEventListener("blur", release);
    window.addEventListener("pagehide", release);
    window.addEventListener("pointerup", release);
    document.addEventListener("visibilitychange", hidden);
    return () => {
      release();
      window.removeEventListener("blur", release);
      window.removeEventListener("pagehide", release);
      window.removeEventListener("pointerup", release);
      document.removeEventListener("visibilitychange", hidden);
    };
  }, []);

  const activeOperations = operations.filter((operation) => !finalStates.has(operation.state));
  const activeOperationKey = JSON.stringify(activeOperations.map(({ target }) => target.request_id));
  // Follow the commands still in flight, eight per round, until the device reports how each ended.
  useEffect(() => {
    if (!session || activeOperations.length === 0) return;
    const controller = new AbortController();
    let timer = 0;
    let next = 0;
    async function observe() {
      const batch = activeOperations.slice(next, next + 8);
      next = next + batch.length >= activeOperations.length ? 0 : next + batch.length;
      const updates = await Promise.all(batch.map(async ({ target }): Promise<[string, string | undefined]> => {
        const query = new URLSearchParams({ cluster_id: target.cluster_id, node_uid: target.node_uid });
        try {
          const status = await readJSON<{ state: string }>(
            `/api/v1/station/stations/${encodeURIComponent(target.name)}/operations/${encodeURIComponent(target.request_id)}?${query}`,
            { signal: controller.signal },
          );
          return [target.request_id, status.state];
        } catch {
          return [target.request_id, undefined];
        }
      }));
      if (controller.signal.aborted) return;
      const states = new Map(updates);
      setOperations((previous) => previous.map((entry) => ({ ...entry, state: states.get(entry.target.request_id) ?? entry.state })));
      timer = window.setTimeout(() => void observe(), 2000);
    }
    timer = window.setTimeout(() => void observe(), 900);
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session, activeOperationKey]);

  function track(target: TargetRequest, action: string) {
    setOperations((previous) => [
      { target, action, state: "queued" },
      ...previous.filter((entry) => entry.target.request_id !== target.request_id),
    ].slice(0, 100));
  }

  // Home moves only while it is held: a begin, a renewal every 650 ms and a release the moment the hold ends.
  function beginHold(station: RobotStation) {
    if (!session || inFlight.current || holdActive.current) return;
    holdActive.current = true;
    const target = requestTarget(station, commandID());
    let held = true;
    let timer = 0;
    const send = (action: string, keepalive = false) => readJSON(`${base}/robots/pose`, {
      method: "POST",
      keepalive,
      headers: { "Content-Type": "application/json", Authorization: `Bearer ${session.token}` },
      body: JSON.stringify({ action, robots: [target] }),
    });
    const release = () => {
      if (!held) return;
      held = false;
      holdActive.current = false;
      window.clearTimeout(timer);
      releaseHold.current = () => {};
      setHoldTarget("");
      void send("hold-release", true).catch(() => {});
    };
    const renew = async () => {
      if (!held) return;
      try {
        await send("hold-renew");
        if (held) timer = window.setTimeout(() => void renew(), 650);
      } catch {
        release();
      }
    };
    releaseHold.current = release;
    setHoldTarget(guestStationKey(station));
    void send("hold-begin")
      .then(() => {
        track(target, "回位");
        if (held) void renew();
        else void send("hold-release", true).catch(() => {});
      })
      .catch(() => {
        release();
        setMessage("回位请求未确认");
      });
  }

  async function logout() {
    if (!session) return;
    releaseHold.current();
    try {
      const response = await guestFetch("/api/iam/logout", { method: "POST", headers: { Authorization: `Bearer ${session.token}` } });
      if (!response.ok && response.status !== 401) throw new Error("退出登录失败");
      window.location.replace(withWebBase("/login"));
    } catch {
      setMessage("退出登录失败，请重试");
    }
  }

  async function operate(action: Action, targets: RobotStation[]) {
    if (!session || inFlight.current || targets.length === 0) return;
    releaseHold.current();
    if (action !== "stop" && !(await confirmInPage(`确认对 ${targets.length} 台机器人执行「${actionLabels[action]}」？`, actionLabels[action], true))) return;
    // A retry of the same command on the same robot reuses its request ID, so the device runs it once.
    const commands = targets.map((target) => {
      const key = JSON.stringify([action, guestStationKey(target)]);
      const id = requests.current.get(key) ?? commandID();
      requests.current.set(key, id);
      return { key, target, data: requestTarget(target, id) };
    });
    inFlight.current = true;
    setBusy(true);
    try {
      const commandOptions = (body: unknown) => ({
        headers: { "Content-Type": "application/json", Authorization: `Bearer ${session.token}` },
        body: JSON.stringify(body),
      });
      let receipts: Receipt[];
      if (action === "restart") {
        const [command] = commands;
        const { name, ...body } = command.data;
        const query = new URLSearchParams({ namespace: command.target.metadata.namespace });
        receipts = [await readJSON<Receipt>(`${base}/nodes/${encodeURIComponent(name)}/machine-restart?${query}`, { method: "POST", ...commandOptions(body) })];
      } else if (action === "stop") {
        receipts = await readJSON<Receipt[]>(`${base}/robots/pose`, { method: "POST", ...commandOptions({ action, robots: commands.map((command) => command.data) }) });
      } else {
        receipts = await readJSON<Receipt[]>(`${base}/robots/power`, { method: "PUT", ...commandOptions({ desired: action, robots: commands.map((command) => command.data) }) });
      }
      if (receipts.length !== commands.length) throw new Error("操作回执数量不匹配，请重试");
      let queued = 0;
      receipts.forEach((receipt, index) => {
        if (receipt.status !== 202) return;
        requests.current.delete(commands[index].key);
        track(commands[index].data, actionLabels[action]);
        queued += 1;
      });
      setMessage(`已接收 ${queued} / ${commands.length} 条指令`);
    } catch (error) {
      setMessage(error instanceof Error ? error.message : "操作提交失败");
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }

  return <GuestStationsPage
    stations={stations}
    userName={session?.user.username}
    onLogout={() => void logout()}
    message={message}
    onRefresh={() => setRefresh((key) => key + 1)}
    busy={busy}
    holdKey={holdTarget}
    onHoldStart={beginHold}
    onHoldEnd={() => releaseHold.current()}
    onOperate={(action, targets) => void operate(action, targets)}
    detail={detail}
    onOpenDetail={(station) => {
      setBodyState(undefined);
      setDetail(station);
    }}
    onCloseDetail={() => setDetail(undefined)}
    detailBody={<pre>{bodyState ? JSON.stringify(bodyState, null, 2) : "读取本体状态中…"}</pre>}
    operations={operations.map((operation) => ({
      id: operation.target.request_id,
      name: operation.target.name,
      action: operation.action,
      state: statusText[operation.state] ?? operation.state,
    }))}
    allowCameraFetch
  />;
}

createRoot(document.getElementById("root")!).render(<StationOperator />);
