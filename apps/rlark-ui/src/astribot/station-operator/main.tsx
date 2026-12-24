import { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import "../../styles.css";
import "../styles.css";
// The frame, toolbar and cards come from the administrator's station page; this entry renders them directly.
import "../pages/Stations.css";
import "../pages/StationsSelection.css";
import "../pages/StationsCards.css";
import { withWebBase } from "../lib/webBase";
import { guestFetch, loadStations, readJSON, type Session } from "./client";
import type { RobotStation } from "./guestStation";
import { GuestStationsPage } from "./GuestStationsPage";
import { statusText } from "./operatorActions";
import { useOperatorCommands } from "./useOperatorCommands";

const STATION_POLL_MS = 5000;

function useSession(setMessage: (message: string) => void): Session | undefined {
  const [session, setSession] = useState<Session>();
  useEffect(() => {
    const controller = new AbortController();
    readJSON<Session>("/api/iam/session", { signal: controller.signal })
      .then((current) => {
        const permitted = current.role === "robot-operator" && Boolean(current.token);
        if (permitted) setSession(current);
        setMessage(permitted ? "" : "该会话不具备机器人操作员权限");
      })
      .catch((error: Error) => { if (!controller.signal.aborted) setMessage(error.message); });
    return () => controller.abort();
  }, [setMessage]);
  return session;
}

// The list follows the robots while the page is visible and nothing pauses it.
function useStationList(session: Session | undefined, paused: boolean) {
  const [stations, setStations] = useState<RobotStation[]>([]);
  const [error, setError] = useState("");
  const [generation, setGeneration] = useState(0);
  useEffect(() => {
    if (!session || paused) return;
    const controller = new AbortController();
    let timer = 0;
    const load = async () => {
      try {
        const loaded = await loadStations(controller.signal);
        if (controller.signal.aborted) return;
        setStations(loaded);
        setError("");
      } catch (failure) {
        if (controller.signal.aborted) return;
        setError((failure as Error).message);
      }
      schedule();
    };
    const schedule = () => {
      timer = window.setTimeout(() => (document.hidden ? schedule() : void load()), STATION_POLL_MS);
    };
    void load();
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [session, generation, paused]);
  return { stations, error, refresh: () => setGeneration((current) => current + 1) };
}

// The opened robot and its body state, as the text of the detail dialog.
function useRobotDetail() {
  const [detail, setDetail] = useState<RobotStation>();
  const [text, setText] = useState("");
  useEffect(() => {
    if (!detail) return;
    const controller = new AbortController();
    const query = new URLSearchParams({ cluster_id: detail.spec.clusterID, node_uid: detail.spec.nodeUID });
    readJSON<unknown>(`/api/v1/station/stations/${encodeURIComponent(detail.metadata.name)}/body-state?${query}`, { signal: controller.signal })
      .then((bodyState) => setText(JSON.stringify(bodyState, null, 2)))
      .catch((error: Error) => { if (!controller.signal.aborted) setText(error.message); });
    return () => controller.abort();
  }, [detail]);
  const open = (next: RobotStation) => {
    setText("读取本体状态中…");
    setDetail(next);
  };
  return { detail, text, open, close: () => setDetail(undefined) };
}

// The robot operator's (guest) page: the administrator's site-node frame and cards, limited to power, driver, a
// held home and a whole-machine restart. Unlike the console it is in Chinese only and passes zh to every shared
// component. Every request goes through an allowlist of what the role may call.
function StationOperator() {
  const [message, setMessage] = useState("正在确认登录状态…");
  const session = useSession(setMessage);
  const { operations, busy, holdTarget, beginHold, releaseHold, operate } = useOperatorCommands(session, setMessage);
  // The list stands still during a hold: the button under the operator's finger must stay there and enabled to see
  // the release.
  const list = useStationList(session, Boolean(holdTarget));
  const opened = useRobotDetail();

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
    stations={list.stations} userName={session?.user.username} onLogout={() => void logout()}
    message={[list.error, message].filter(Boolean).join("；")}
    onRefresh={() => { setMessage(""); list.refresh(); }} busy={busy}
    holdKey={holdTarget} onHoldStart={beginHold} onHoldEnd={() => releaseHold.current()}
    onOperate={(action, targets) => void operate(action, targets)}
    detail={opened.detail} onOpenDetail={opened.open} onCloseDetail={opened.close}
    detailBody={<pre>{opened.text}</pre>}
    operations={operations.map((op) => ({
      id: op.target.request_id, name: op.target.name, action: op.action, state: statusText[op.state] ?? op.state,
    }))}
  />;
}

createRoot(document.getElementById("root")!).render(<StationOperator />);
