import { useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import type { StationItem } from "../api";
import "./station-operator.css";

type RobotStation = StationItem & {
  spec: StationItem["spec"] & { clusterID: string };
  status?: {
    node?: {
      state?: string;
      powerState?: string;
      controlsReady?: boolean;
      holdReady?: boolean;
      restartReady?: boolean;
    };
  };
};
type Session = { role: string; token: string; user: { username: string } };
type Action = "ready" | "powered" | "off" | "stop" | "restart";
type Receipt = { status: number };
type TargetRequest = {
  cluster_id: string;
  name: string;
  node_uid: string;
  request_id: string;
};
type TrackedOperation = {
  target: TargetRequest;
  action: string;
  state: string;
};
const finalStates = new Set([
  "completed",
  "stopped",
  "failed",
  "refused",
  "expired",
  "target-changed",
  "observation-timeout",
]);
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

const base = "/api/v1/rlinf.io/v1alpha1";
const wallView = "head";
const powerStateText: Record<string, string> = {
  off: "已下电",
  powered: "已上电",
  ready: "驱动运行中",
  estop: "急停",
  fault: "故障",
};

const labels: Record<Action, string> = {
  ready: "上电并启动驱动",
  powered: "保持上电并关闭驱动",
  off: "关闭驱动并下电",
  stop: "停止回位",
  restart: "整机重启",
};

function stationKey(station: RobotStation): string {
  return JSON.stringify([
    station.spec.clusterID,
    station.metadata.name,
    station.spec.nodeUID,
  ]);
}

function commandID(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
}

async function readJSON<T>(
  path: string,
  options: RequestInit = {},
): Promise<T> {
  const response = await fetch(path, {
    ...options,
    cache: "no-store",
    credentials: "same-origin",
  });
  if (response.status === 401) {
    window.location.replace("/login");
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
    const page = await readJSON<{ items: RobotStation[]; continue?: string }>(
      `/api/v1/station/stations?${query}`,
      { signal },
    );
    items.push(...page.items);
    next = page.continue;
    if (next && visited.has(next)) throw new Error("场站分页游标重复");
    if (next) visited.add(next);
  } while (next);
  return items;
}

function liveAddress(station: RobotStation, session: number) {
  const query = new URLSearchParams({
    namespace: station.metadata.namespace,
    node_uid: station.spec.nodeUID,
    refresh: String(session),
  });
  return `${base}/nodes/${encodeURIComponent(station.metadata.name)}/cameras/${wallView}/stream?${query}`;
}

function LiveCamera({ station }: { station: RobotStation }) {
  const [epoch, setEpoch] = useState(Date.now);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    const next = window.setTimeout(
      () => {
        setFailed(false);
        setEpoch(Date.now());
      },
      failed ? 3000 : 11000,
    );
    return () => window.clearTimeout(next);
  }, [epoch, failed]);
  return failed ? (
    <span role="status">正在重连摄像头</span>
  ) : (
    <img
      loading="lazy"
      alt={`${station.metadata.name} 头部相机`}
      key={epoch}
      src={liveAddress(station, epoch)}
      onError={() => setFailed(true)}
    />
  );
}

function requestTarget(target: RobotStation, id: string): TargetRequest {
  return {
    cluster_id: target.spec.clusterID,
    name: target.metadata.name,
    node_uid: target.spec.nodeUID,
    request_id: id,
  };
}

function StationOperator() {
  const [session, setSession] = useState<Session>();
  const [message, setMessage] = useState("正在确认登录状态…");
  const [stations, setStations] = useState<RobotStation[]>([]);
  const [search, setSearch] = useState("");
  const [wall, setWall] = useState(false);
  const [wallPage, setWallPage] = useState(0);
  const [operations, setOperations] = useState<TrackedOperation[]>([]);
  const [holdTarget, setHoldTarget] = useState("");
  const releaseHold = useRef<() => void>(() => {});
  const holdActive = useRef(false);
  const [selected, setSelected] = useState<string[]>([]);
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
        const active = new Set(
          items
            .filter((item) => item.status?.node?.state === "Bound")
            .map(stationKey),
        );
        setStations(items);
        setSelected((keys) => keys.filter((key) => active.has(key)));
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
    const query = new URLSearchParams({
      cluster_id: detail.spec.clusterID,
      node_uid: detail.spec.nodeUID,
    });
    void readJSON<unknown>(
      `/api/v1/station/stations/${encodeURIComponent(detail.metadata.name)}/body-state?${query}`,
      { signal: controller.signal },
    )
      .then(setBodyState)
      .catch((error: Error) => {
        if (!controller.signal.aborted) setMessage(error.message);
      });
    return () => controller.abort();
  }, [detail, session]);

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

  const activeOperations = operations.filter(
    (operation) => !finalStates.has(operation.state),
  );
  const activeOperationKey = JSON.stringify(
    activeOperations.map(({ target }) => target.request_id),
  );
  useEffect(() => {
    if (!session || activeOperations.length === 0) return;
    const controller = new AbortController();
    let timer: number;
    let next = 0;
    async function observe() {
      const batch = activeOperations.slice(next, next + 8);
      next =
        next + batch.length >= activeOperations.length
          ? 0
          : next + batch.length;
      const updates = await Promise.all(
        batch.map(async ({ target }) => {
          const query = new URLSearchParams({
            cluster_id: target.cluster_id,
            node_uid: target.node_uid,
          });
          try {
            const status = await readJSON<{ state: string }>(
              `/api/v1/station/stations/${encodeURIComponent(target.name)}/operations/${encodeURIComponent(target.request_id)}?${query}`,
              { signal: controller.signal },
            );
            return [target.request_id, status.state] as const;
          } catch {
            return [target.request_id, undefined] as const;
          }
        }),
      );
      if (controller.signal.aborted) return;
      const states = new Map(updates);
      setOperations((previous) =>
        previous.map((entry) => ({
          ...entry,
          state: states.get(entry.target.request_id) ?? entry.state,
        })),
      );
      timer = window.setTimeout(() => void observe(), 2000);
    }
    timer = window.setTimeout(() => void observe(), 900);
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [session, activeOperationKey]);

  function track(target: TargetRequest, action: string) {
    setOperations((previous) =>
      [
        { target, action, state: "queued" },
        ...previous.filter(
          (entry) => entry.target.request_id !== target.request_id,
        ),
      ].slice(0, 100),
    );
  }

  function beginHold(station: RobotStation) {
    if (!session || inFlight.current || holdActive.current) return;
    holdActive.current = true;
    const target = requestTarget(station, commandID());
    let held = true;
    let timer = 0;
    const send = (action: string, keepalive = false) =>
      readJSON<Receipt>(`${base}/robots/pose`, {
        method: "POST",
        keepalive,
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${session.token}`,
        },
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
    setHoldTarget(stationKey(station));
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
      const response = await fetch("/api/iam/logout", {
        method: "POST",
        credentials: "same-origin",
        headers: { Authorization: `Bearer ${session.token}` },
      });
      if (!response.ok && response.status !== 401)
        throw new Error("退出登录失败");
      window.location.replace("/login");
    } catch {
      setMessage("退出登录失败，请重试");
    }
  }

  async function operate(action: Action, targets: RobotStation[]) {
    if (!session || inFlight.current || targets.length === 0) return;
    releaseHold.current();
    if (
      action !== "stop" &&
      !window.confirm(
        `确认对 ${targets.length} 台机器人执行「${labels[action]}」？`,
      )
    )
      return;
    const commands = targets.map((target) => {
      const key = JSON.stringify([action, stationKey(target)]);
      const id = requests.current.get(key) ?? commandID();
      requests.current.set(key, id);
      return {
        key,
        target,
        data: requestTarget(target, id),
      };
    });
    inFlight.current = true;
    setBusy(true);
    try {
      const commandOptions = (body: unknown): RequestInit => ({
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${session.token}`,
        },
        body: JSON.stringify(body),
      });
      let receipts: Receipt[];
      if (action === "restart") {
        const command = commands[0];
        const { name, ...body } = command.data;
        const query = new URLSearchParams({
          namespace: command.target.metadata.namespace,
        });
        receipts = [
          await readJSON<Receipt>(
            `${base}/nodes/${encodeURIComponent(name)}/machine-restart?${query}`,
            { ...commandOptions(body), method: "POST" },
          ),
        ];
      } else if (action === "stop") {
        receipts = await readJSON<Receipt[]>(`${base}/robots/pose`, {
          ...commandOptions({
            action,
            robots: commands.map((command) => command.data),
          }),
          method: "POST",
        });
      } else {
        receipts = await readJSON<Receipt[]>(`${base}/robots/power`, {
          ...commandOptions({
            desired: action,
            robots: commands.map((command) => command.data),
          }),
          method: "PUT",
        });
      }
      if (receipts.length !== commands.length)
        throw new Error("操作回执数量不匹配，请重试");
      let queued = 0;
      receipts.forEach((receipt, index) => {
        if (receipt.status === 202) {
          requests.current.delete(commands[index].key);
          track(commands[index].data, labels[action]);
          queued += 1;
        }
      });
      setMessage(`已接收 ${queued} / ${commands.length} 条指令`);
    } catch (error) {
      setMessage(error instanceof Error ? error.message : "操作提交失败");
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }

  const visible = stations.filter((item) =>
    [item.metadata.name, item.spec.clusterID, item.spec.nodeUID].some((value) =>
      value?.toLowerCase().includes(search.trim().toLowerCase()),
    ),
  );
  const selectedStations = stations.filter(
    (item) =>
      item.status?.node?.state === "Bound" &&
      item.status.node.controlsReady &&
      selected.includes(stationKey(item)),
  );
  const actions: Action[] = ["ready", "powered", "off", "stop"];
  const list = wall
    ? visible.slice(wallPage * 12, wallPage * 12 + 12)
    : visible;
  return (
    <main className="station-operator">
      <header>
        <h1>场站节点</h1>
        {session && (
          <div>
            {session.user.username}{" "}
            <button onClick={() => void logout()}>退出登录</button>
          </div>
        )}
      </header>
      {message && <p role="status">{message}</p>}
      {session && (
        <>
          <section className="station-operator-toolbar" aria-label="场站工具">
            <input
              aria-label="搜索场站"
              placeholder="搜索节点、集群或 UID"
              value={search}
              onChange={(event) => {
                setSearch(event.target.value);
                setWallPage(0);
              }}
            />
            <button onClick={() => setRefresh((key) => key + 1)}>刷新</button>
            <button aria-pressed={wall} onClick={() => setWall(!wall)}>
              {wall ? "列表" : "相机墙"}
            </button>
            <button
              onClick={() =>
                setSelected(
                  visible
                    .filter(
                      (item) =>
                        item.status?.node?.state === "Bound" &&
                        item.status.node.controlsReady,
                    )
                    .map(stationKey),
                )
              }
            >
              选择当前在线节点
            </button>
            <button onClick={() => setSelected([])}>清空选择</button>
            {wall && (
              <>
                <button
                  disabled={wallPage === 0}
                  onClick={() => setWallPage(wallPage - 1)}
                >
                  上一页
                </button>
                <button
                  disabled={(wallPage + 1) * 12 >= visible.length}
                  onClick={() => setWallPage(wallPage + 1)}
                >
                  下一页
                </button>
              </>
            )}
          </section>
          <section className="station-operator-toolbar" aria-label="批量操作">
            {actions.map((action) => (
              <button
                key={action}
                disabled={busy || selectedStations.length === 0}
                onClick={() => void operate(action, selectedStations)}
              >
                {labels[action]}
              </button>
            ))}
          </section>
          <p id="hold-instructions">
            在机器人旁确认周围安全后按住回位，松开即发出停止请求。
          </p>
          <section
            className={wall ? "station-operator-wall" : "station-operator-list"}
            aria-label="场站列表"
          >
            {list.map((station) => {
              const key = stationKey(station);
              const node = station.status?.node;
              const online = node?.state === "Bound";
              return (
                <article key={key}>
                  <label>
                    <input
                      type="checkbox"
                      checked={selected.includes(key)}
                      disabled={!online || !node?.controlsReady}
                      onChange={(event) => {
                        const checked = event.target.checked;
                        setSelected((keys) =>
                          checked
                            ? [...new Set([...keys, key])]
                            : keys.filter((candidate) => candidate !== key),
                        );
                      }}
                    />{" "}
                    {station.metadata.name}
                  </label>
                  <span>
                    {station.spec.clusterID} · {node?.state ?? "未知"}
                    {node?.powerState &&
                      ` · ${powerStateText[node.powerState] ?? ""}`}
                    {online && !node?.controlsReady && " · 控制服务未就绪"}
                  </span>
                  {wall && online && <LiveCamera station={station} />}
                  <button
                    disabled={
                      !online ||
                      !node?.holdReady ||
                      busy ||
                      Boolean(holdTarget && holdTarget !== key)
                    }
                    aria-pressed={holdTarget === key}
                    aria-describedby="hold-instructions"
                    className="station-operator-hold"
                    onPointerDown={(event) => {
                      if (event.button !== 0 || !event.isPrimary) return;
                      event.currentTarget.setPointerCapture(event.pointerId);
                      beginHold(station);
                    }}
                    onLostPointerCapture={() => releaseHold.current()}
                    onPointerCancel={() => releaseHold.current()}
                    onKeyDown={(event) => {
                      if (
                        (event.key === " " || event.key === "Enter") &&
                        !event.repeat
                      ) {
                        event.preventDefault();
                        beginHold(station);
                      }
                    }}
                    onKeyUp={(event) => {
                      if (event.key === " " || event.key === "Enter")
                        releaseHold.current();
                    }}
                    onBlur={() => releaseHold.current()}
                  >
                    按住回位
                  </button>
                  <button
                    disabled={!online}
                    onClick={() => {
                      setBodyState(undefined);
                      setDetail(station);
                    }}
                  >
                    详情
                  </button>
                  <button
                    disabled={!online || !node?.restartReady || busy}
                    onClick={() => void operate("restart", [station])}
                  >
                    {labels.restart}
                  </button>
                </article>
              );
            })}
          </section>
          {operations.length > 0 && (
            <section aria-label="设备执行结果">
              <h2>设备执行结果</h2>
              <ul>
                {operations.map(({ target, action, state }) => (
                  <li key={target.request_id}>
                    {target.name} · {action} · {statusText[state] ?? state}
                  </li>
                ))}
              </ul>
            </section>
          )}
          {detail && (
            <section
              className="station-operator-detail"
              aria-label="机器人详情"
            >
              <h2>{detail.metadata.name}</h2>
              <button onClick={() => setDetail(undefined)}>关闭详情</button>
              <pre>
                {bodyState
                  ? JSON.stringify(bodyState, null, 2)
                  : "读取本体状态中…"}
              </pre>
            </section>
          )}
        </>
      )}
    </main>
  );
}

createRoot(document.getElementById("root")!).render(<StationOperator />);
