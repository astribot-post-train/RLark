import { useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import type { StationItem } from "../api";
import "./station-operator.css";

type RobotStation = StationItem & {
  spec: StationItem["spec"] & { clusterID: string };
  status?: { node?: { state?: string; powerState?: string; controlsReady?: boolean; restartReady?: boolean } };
};
type Session = { role: string; token: string; user: { username: string } };
type Action = "ready" | "powered" | "off" | "home" | "stop" | "restart";
type Receipt = { status: number };
const base = "/api/v1/rlinf.io/v1alpha1";
const wallView = "head";
const powerStateText: Record<string, string> = {
  off: "已下电", powered: "已上电", ready: "驱动运行中", estop: "急停", fault: "故障",
};

const labels: Record<Action, string> = {
  ready: "上电并启动驱动",
  powered: "保持上电并关闭驱动",
  off: "关闭驱动并下电",
  home: "回位",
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

function StationOperator() {
  const [session, setSession] = useState<Session>();
  const [message, setMessage] = useState("正在确认登录状态…");
  const [stations, setStations] = useState<RobotStation[]>([]);
  const [search, setSearch] = useState("");
  const [wall, setWall] = useState(false);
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

  async function logout() {
    if (!session) return;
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
        data: {
          cluster_id: target.spec.clusterID,
          name: target.metadata.name,
          node_uid: target.spec.nodeUID,
          request_id: id,
        },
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
      } else if (action === "home" || action === "stop") {
        receipts = await readJSON<Receipt[]>(
          `${base}/robots/pose`,
          {
            ...commandOptions({ action, robots: commands.map((command) => command.data) }),
            method: "POST",
          },
        );
      } else {
        receipts = await readJSON<Receipt[]>(
          `${base}/robots/power`,
          {
            ...commandOptions({ desired: action, robots: commands.map((command) => command.data) }),
            method: "PUT",
          },
        );
      }
      if (receipts.length !== commands.length)
        throw new Error("操作回执数量不匹配，请重试");
      let queued = 0;
      receipts.forEach((receipt, index) => {
        if (receipt.status === 202) {
          requests.current.delete(commands[index].key);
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
      item.status?.node?.state === "Bound" && item.status.node.controlsReady &&
      selected.includes(stationKey(item)),
  );
  const actions: Action[] = ["ready", "powered", "off", "home", "stop"];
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
              onChange={(event) => setSearch(event.target.value)}
            />
            <button onClick={() => setRefresh((key) => key + 1)}>刷新</button>
            <button aria-pressed={wall} onClick={() => setWall(!wall)}>
              {wall ? "列表" : "相机墙"}
            </button>
            <button
              onClick={() =>
                setSelected(
                  visible
                    .filter((item) => item.status?.node?.state === "Bound" && item.status.node.controlsReady)
                    .map(stationKey),
                )
              }
            >
              选择当前在线节点
            </button>
            <button onClick={() => setSelected([])}>清空选择</button>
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
          <section
            className={wall ? "station-operator-wall" : "station-operator-list"}
            aria-label="场站列表"
          >
            {visible.map((station) => {
              const key = stationKey(station);
              const node = station.status?.node;
              const online = node?.state === "Bound";
              const query = new URLSearchParams({
                namespace: station.metadata.namespace,
                node_uid: station.spec.nodeUID,
              });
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
                    {station.spec.clusterID} ·{" "}
                    {node?.state ?? "未知"}
                    {node?.powerState && ` · ${powerStateText[node.powerState] ?? ""}`}
                    {online && !node?.controlsReady && " · 控制服务未就绪"}
                  </span>
                  {wall && online && (
                    <img
                      loading="lazy"
                      alt={`${station.metadata.name} 头部相机`}
                      src={`${base}/nodes/${encodeURIComponent(station.metadata.name)}/cameras/${wallView}.jpg?${query}`}
                    />
                  )}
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
