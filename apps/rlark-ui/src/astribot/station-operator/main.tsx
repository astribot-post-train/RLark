import { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import "../../styles.css";
import "../styles.css";
// The frame, toolbar and cards come from the administrator's station page; this entry renders them directly.
import "../pages/Stations.css";
import "../pages/StationsCards.css";
import { withWebBase } from "../lib/webBase";
import { guestFetch, loadStations, readJSON, statusText, type RobotStation, type Session } from "./client";
import { GuestStationsPage } from "./GuestStationsPage";
import { useOperatorCommands } from "./useOperatorCommands";

function useAbortableLoad(
  enabled: boolean,
  run: (signal: AbortSignal) => Promise<void>,
  onError: (message: string) => void,
  deps: unknown[],
) {
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    void run(controller.signal).catch((error: Error) => {
      if (!controller.signal.aborted) onError(error.message);
    });
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);
}

// The robot operator's (guest) page: the administrator's site-node frame and cards, limited to power, driver, a
// held home and a whole-machine restart. Every request goes through an allowlist of what the role may call.
function StationOperator() {
  const [session, setSession] = useState<Session>();
  const [message, setMessage] = useState("正在确认登录状态…");
  const [stations, setStations] = useState<RobotStation[]>([]);
  const [refresh, setRefresh] = useState(0);
  const [detail, setDetail] = useState<RobotStation>();
  const [bodyState, setBodyState] = useState<unknown>();

  useAbortableLoad(true, async (signal) => {
    const current = await readJSON<Session>("/api/iam/session", { signal });
    if (current.role !== "robot-operator" || !current.token) { setMessage("该会话不具备机器人操作员权限"); return; }
    setSession(current);
    setMessage("");
  }, setMessage, []);

  useAbortableLoad(Boolean(session), async (signal) => {
    setStations(await loadStations(signal));
    setMessage("");
  }, setMessage, [session, refresh]);

  useAbortableLoad(Boolean(detail && session), async (signal) => {
    if (!detail) return;
    const query = new URLSearchParams({ cluster_id: detail.spec.clusterID, node_uid: detail.spec.nodeUID });
    setBodyState(await readJSON(`/api/v1/station/stations/${encodeURIComponent(detail.metadata.name)}/body-state?${query}`, { signal }));
  }, setMessage, [detail, session]);

  const { operations, busy, holdTarget, beginHold, releaseHold, operate } = useOperatorCommands(session, setMessage);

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

  return <GuestStationsPage
    stations={stations} userName={session?.user.username} onLogout={() => void logout()}
    message={message} onRefresh={() => setRefresh((k) => k + 1)} busy={busy}
    holdKey={holdTarget} onHoldStart={beginHold} onHoldEnd={() => releaseHold.current()}
    onOperate={(action, targets) => void operate(action, targets)}
    detail={detail} onOpenDetail={(station) => { setBodyState(undefined); setDetail(station); }}
    onCloseDetail={() => setDetail(undefined)}
    detailBody={<pre>{bodyState ? JSON.stringify(bodyState, null, 2) : "读取本体状态中…"}</pre>}
    operations={operations.map((op) => ({
      id: op.target.request_id, name: op.target.name, action: op.action, state: statusText[op.state] ?? op.state,
    }))}
  />;
}

createRoot(document.getElementById("root")!).render(<StationOperator />);
