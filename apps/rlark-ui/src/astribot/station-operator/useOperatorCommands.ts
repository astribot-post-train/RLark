import { useEffect, useRef, useState } from "react";
import { confirmInPage } from "../components/ConfirmDialog";
import {
  API_BASE,
  actionLabels,
  commandID,
  finalStates,
  guestStationKey,
  jsonCommand,
  readJSON,
  refusalText,
  requestTarget,
  type Action,
  type Receipt,
  type RobotStation,
  type Session,
  type TargetRequest,
  type TrackedOperation,
} from "./client";

async function fetchOperationState(target: TargetRequest, signal: AbortSignal): Promise<[string, string | undefined]> {
  const query = new URLSearchParams({ cluster_id: target.cluster_id, node_uid: target.node_uid });
  try {
    const status = await readJSON<{ state: string }>(
      `/api/v1/station/stations/${encodeURIComponent(target.name)}/operations/${encodeURIComponent(target.request_id)}?${query}`,
      { signal },
    );
    return [target.request_id, status.state];
  } catch {
    return [target.request_id, undefined];
  }
}

function useOperationObserver(
  session: Session | undefined,
  operations: TrackedOperation[],
  setOperations: (update: (prev: TrackedOperation[]) => TrackedOperation[]) => void,
) {
  const activeOperations = operations.filter((op) => !finalStates.has(op.state));
  const activeKey = JSON.stringify(activeOperations.map(({ target }) => target.request_id));
  // Follow the commands still in flight, eight per round, until the device reports how each ended.
  useEffect(() => {
    if (!session || activeOperations.length === 0) return;
    const controller = new AbortController();
    let timer = 0;
    let next = 0;
    async function observe() {
      const batch = activeOperations.slice(next, next + 8);
      next = next + batch.length >= activeOperations.length ? 0 : next + batch.length;
      const updates = await Promise.all(batch.map(({ target }) => fetchOperationState(target, controller.signal)));
      if (controller.signal.aborted) return;
      const states = new Map(updates);
      setOperations((prev) => prev.map((entry) => ({ ...entry, state: states.get(entry.target.request_id) ?? entry.state })));
      timer = window.setTimeout(() => void observe(), 2000);
    }
    timer = window.setTimeout(() => void observe(), 900);
    return () => { controller.abort(); window.clearTimeout(timer); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session, activeKey]);
}

function startHoldSession(
  token: string,
  target: TargetRequest,
  onBegin: () => void,
  onEnd: () => void,
  onError: () => void,
): () => void {
  let held = true;
  let timer = 0;
  const send = (action: string, keepalive = false) =>
    readJSON(`${API_BASE}/robots/pose`, { method: "POST", keepalive, ...jsonCommand(token, { action, robots: [target] }) });
  const release = () => {
    if (!held) return;
    held = false;
    window.clearTimeout(timer);
    onEnd();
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
  void send("hold-begin")
    .then(() => {
      onBegin();
      if (held) void renew();
      else void send("hold-release", true).catch(() => {});
    })
    .catch(() => {
      release();
      onError();
    });
  return release;
}

// Home moves only while it is held: a begin, a renewal every 650 ms and a release the moment the hold ends.
function useHoldHome(
  session: Session | undefined,
  inFlight: { current: boolean },
  track: (target: TargetRequest, action: string) => void,
  setMessage: (msg: string) => void,
) {
  const [holdTarget, setHoldTarget] = useState("");
  const releaseHold = useRef<() => void>(() => {});
  const holdActive = useRef(false);

  useEffect(() => {
    const release = () => releaseHold.current();
    const hidden = () => { if (document.hidden) release(); };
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

  function beginHold(station: RobotStation) {
    if (!session || inFlight.current || holdActive.current) return;
    holdActive.current = true;
    const target = requestTarget(station, commandID());
    setHoldTarget(guestStationKey(station));
    releaseHold.current = startHoldSession(
      session.token,
      target,
      () => track(target, "回位"),
      () => {
        holdActive.current = false;
        releaseHold.current = () => {};
        setHoldTarget("");
      },
      () => setMessage("回位请求未确认"),
    );
  }

  return { holdTarget, beginHold, releaseHold };
}

// How long a repeated press counts as a retry of the same command: the server's own observation window.
const RETRY_WINDOW_MS = 60_000;

type PreparedCommand = { key: string; target: RobotStation; data: TargetRequest };

async function sendOperatorAction(token: string, action: Action, commands: PreparedCommand[]): Promise<Receipt[]> {
  const opts = (body: unknown) => jsonCommand(token, body);
  if (action === "restart") {
    const [command] = commands;
    const { name, ...body } = command.data;
    const query = new URLSearchParams({ namespace: command.target.metadata.namespace });
    return [await readJSON<Receipt>(`${API_BASE}/nodes/${encodeURIComponent(name)}/machine-restart?${query}`, { method: "POST", ...opts(body) })];
  }
  if (action === "stop") {
    return readJSON<Receipt[]>(`${API_BASE}/robots/pose`, { method: "POST", ...opts({ action, robots: commands.map((c) => c.data) }) });
  }
  return readJSON<Receipt[]>(`${API_BASE}/robots/power`, { method: "PUT", ...opts({ desired: action, robots: commands.map((c) => c.data) }) });
}

export function useOperatorCommands(session: Session | undefined, setMessage: (msg: string) => void) {
  const [operations, setOperations] = useState<TrackedOperation[]>([]);
  const [busy, setBusy] = useState(false);
  const requests = useRef(new Map<string, { id: string; sentAt: number }>());
  const inFlight = useRef(false);

  const track = (target: TargetRequest, action: string) => {
    setOperations((prev) => [
      { target, action, state: "queued" },
      ...prev.filter((entry) => entry.target.request_id !== target.request_id),
    ].slice(0, 100));
  };
  useOperationObserver(session, operations, setOperations);
  const { holdTarget, beginHold, releaseHold } = useHoldHome(session, inFlight, track, setMessage);

  async function operate(action: Action, targets: RobotStation[]) {
    if (!session || inFlight.current || targets.length === 0) return;
    releaseHold.current();
    if (action !== "stop" && !(await confirmInPage(
      `确认对 ${targets.length} 台机器人执行「${actionLabels[action]}」：${targets.map((target) => target.metadata.name).join("、")}？\n\n请确认这些机器人周围安全、现场有人守着急停。`,
      actionLabels[action], true,
    ))) return;
    // A retry of the same command on the same robot reuses its request ID, so the device runs it once. A later press is
    // a new command: under the old ID the server would accept it and run nothing. A request refused with 409 will not be
    // taken any more either: the next press is a request of its own.
    const now = Date.now();
    const commands: PreparedCommand[] = targets.map((target) => {
      const key = JSON.stringify([action, guestStationKey(target)]);
      const sent = requests.current.get(key);
      const request = sent && now - sent.sentAt < RETRY_WINDOW_MS ? sent : { id: commandID(), sentAt: now };
      requests.current.set(key, request);
      return { key, target, data: requestTarget(target, request.id) };
    });
    inFlight.current = true;
    setBusy(true);
    try {
      const receipts = await sendOperatorAction(session.token, action, commands);
      if (receipts.length !== commands.length) throw new Error("操作回执数量不匹配，请重试");
      const refused: string[] = [];
      receipts.forEach((receipt, index) => {
        if (receipt.status !== 202) {
          if (receipt.status === 409) requests.current.delete(commands[index].key);
          refused.push(`${commands[index].data.name}（${refusalText[receipt.reason] ?? receipt.reason}）`);
          return;
        }
        requests.current.delete(commands[index].key);
        track(commands[index].data, actionLabels[action]);
      });
      setMessage(`已接收 ${commands.length - refused.length} / ${commands.length} 条指令${refused.length ? `；未接收：${refused.join("、")}` : ""}`);
    } catch (error) {
      if ((error as { status?: number }).status === 409) commands.forEach(({ key }) => requests.current.delete(key));
      setMessage(error instanceof Error ? error.message : "操作提交失败");
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }

  return { operations, busy, holdTarget, beginHold, releaseHold, operate };
}
