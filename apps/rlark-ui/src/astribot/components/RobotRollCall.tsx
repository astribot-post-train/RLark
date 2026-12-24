import { useCallback, useEffect, useRef, useState } from "react";
import { stationsApi, type RobotRollCallPhase, type RobotRollCallResult } from "../api.js";
import { bilingual } from "../i18n.js";
import { randomUUID } from "../lib/randomUUID.js";
import { robotPowerNote } from "../lib/robotPower.js";
import { requestRollCall, rollCallActive, rollCallBlockReason, rollCallStatus } from "../lib/robotRollCall.js";

interface RollCallRobot { node: string; namespace: string; uid: string; powerNote?: string; zh: boolean }
type Busy = "start" | "stop" | undefined;

// Watches direct receipts while the local operation is outstanding; other consoles read the same phase via Node updates.
// onReply gets the robot's receipt, or nothing when the robot could not be asked.
function useRollCallPoller({ node, namespace, uid }: RollCallRobot, { track, busy, phase, onReply }: {
  track?: string; busy: Busy; phase?: RobotRollCallPhase; onReply: (reply?: RobotRollCallResult) => void;
}) {
  useEffect(() => {
    if (!track || busy || phase === "closed" || phase === "failed") return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const [reply] = await stationsApi.robotRollCall(
          { name: node, namespace, node_uid: uid },
          "roll_call_status",
          track,
          AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]),
        );
        if (controller.signal.aborted) return;
        onReply(reply);
        if (reply.phase === "closed" || reply.phase === "failed") return;
      } catch {
        if (controller.signal.aborted) return;
        onReply();
      }
      timer = setTimeout(poll, 2500);
    };
    timer = setTimeout(poll, 800);
    return () => { controller.abort(); clearTimeout(timer); };
  }, [node, namespace, uid, track, busy, phase, onReply]);
}

type Report = NonNullable<ReturnType<typeof robotPowerNote>["roll_call"]>;

// The roll call to show, from the robot's own report, this page's last receipt and the request it follows (track). A
// completed receipt wins over older reports of that operation; a newer active operation remains visible.
function currentRollCall(report?: Report, result?: RobotRollCallResult, track?: string) {
  const followsOwn = track !== undefined && (rollCallActive(result?.phase) || report?.request_id === track);
  if (rollCallActive(report?.phase) && !followsOwn) return { ...report, running: true };
  const { phase, reason, request_id } = result ?? report ?? {};
  // The robot may have taken a request it has not answered yet.
  if (track && !result?.phase) return { phase, reason, request_id: track, running: true };
  return { phase, reason, request_id: track ?? request_id, running: rollCallActive(phase) };
}

// The roll call of one robot: where it stands, from this page's receipts and the robot's own report, and the press
// that starts or stops it.
function useRollCall(robot: RollCallRobot, startBlock: string) {
  const { node, namespace, uid, powerNote, zh } = robot;
  const observed = robotPowerNote(powerNote).roll_call;
  const report = observed?.node_uid === uid ? observed : undefined;
  const [result, setResult] = useState<RobotRollCallResult>();
  const [track, setTrack] = useState<string>();
  const [busy, setBusy] = useState<Busy>();
  const [closing, setClosing] = useState(false);
  const [unreachable, setUnreachable] = useState(false);
  const click = useRef(false);

  const onReply = useCallback((reply?: RobotRollCallResult) => {
    setUnreachable(!reply?.phase);
    if (reply?.phase) setResult(reply);
  }, []);
  useRollCallPoller(robot, { track, busy, phase: result?.phase, onReply });

  const { phase, reason, request_id: currentID, running } = currentRollCall(report, result, track);

  const change = async () => {
    if (click.current || (!running && startBlock)) return;
    const id = running ? currentID : randomUUID();
    if (!id) return;
    click.current = true;
    setBusy(running ? "stop" : "start");
    setClosing(running);
    setTrack(id);
    setUnreachable(false);
    if (!running) setResult(undefined);
    const outcome = await requestRollCall({ name: node, namespace, node_uid: uid }, running, id, zh);
    if (outcome.kind === "denied") {
      setTrack(undefined);
      setClosing(false);
      setResult({ name: node, namespace, status: outcome.status, reason: outcome.text, phase: "failed" });
    } else if (outcome.kind === "unconfirmed") {
      // The robot may have taken the command even if the server's answer was lost.
      setUnreachable(true);
    } else {
      if (outcome.kind === "cleared") setTrack(undefined);
      setResult(outcome.reply);
    }
    setBusy(undefined);
    click.current = false;
  };

  const closeUnseen = closing && phase !== "stopping";
  const unconfirmed = running && (unreachable || closeUnseen);
  const status = rollCallStatus({ phase, reason, busy, unconfirmed, closing, zh });
  return { running, busy, status, alert: unreachable || phase === "failed", change };
}

export function RobotRollCall({ number, blocked, ...robot }: RollCallRobot & { number?: string; blocked?: string }) {
  const { uid, powerNote, zh } = robot;
  const t = bilingual(zh);
  const startBlock = rollCallBlockReason({ blocked, powerNote, uid, number, zh });
  const { running, busy, status, alert, change } = useRollCall(robot, startBlock);
  const refused = running ? "" : startBlock;
  return (
    <>
      <button
        type="button"
        className={`station-tile-action${running ? " is-call is-active" : ""}`}
        aria-pressed={running}
        disabled={Boolean(busy || refused)}
        title={running ? undefined : startBlock}
        onClick={() => void change()}
      >
        {running ? t("关闭点名", "End roll call") : t("点名", "Roll call")}
      </button>
      {(refused || status) && (
        <small className="station-tile-action-note" role={alert && !refused ? "alert" : "status"}>{refused || status}</small>
      )}
    </>
  );
}
