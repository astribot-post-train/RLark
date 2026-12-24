import { useEffect, useRef, useState } from "react";
import { stationsApi, type RobotRollCallPhase, type RobotRollCallResult } from "../api.js";
import { bilingual } from "../i18n.js";
import { randomUUID } from "../lib/randomUUID.js";
import { robotPowerNote } from "../lib/robotPowerNote.js";
import { requestRollCall, rollCallActive, rollCallBlockReason, rollCallStatus } from "../lib/robotRollCall.js";

function useRollCallPoller(
  node: string,
  namespace: string,
  uid: string,
  track: string | undefined,
  busy: "start" | "stop" | undefined,
  phase: RobotRollCallPhase | undefined,
  setResult: (reply: RobotRollCallResult) => void,
  setUnreachable: (v: boolean) => void,
) {
  // Watch direct receipts while the local operation is outstanding. Other consoles read the same phase via Node updates.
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
        setUnreachable(!reply.phase);
        if (reply.phase) setResult(reply);
        if (reply.phase === "closed" || reply.phase === "failed") return;
      } catch {
        if (controller.signal.aborted) return;
        setUnreachable(true);
      }
      timer = setTimeout(poll, 2500);
    };
    timer = setTimeout(poll, 800);
    return () => { controller.abort(); clearTimeout(timer); };
  }, [node, namespace, uid, track, busy, phase, setResult, setUnreachable]);
}

interface RollCallRobot { node: string; namespace: string; uid: string; powerNote?: string; zh: boolean }

// The roll call of one robot: where it stands, from this page's receipts and the robot's own report, and the press
// that starts or stops it.
function useRollCall({ node, namespace, uid, powerNote, zh }: RollCallRobot, startBlock: string) {
  const observed = robotPowerNote(powerNote).roll_call;
  const report = observed?.node_uid === uid ? observed : undefined;
  const [result, setResult] = useState<RobotRollCallResult>();
  const [track, setTrack] = useState<string>();
  const [busy, setBusy] = useState<"start" | "stop">();
  const [closing, setClosing] = useState(false);
  const [unreachable, setUnreachable] = useState(false);
  const click = useRef(false);

  useRollCallPoller(node, namespace, uid, track, busy, result?.phase, setResult, setUnreachable);

  // A completed local receipt wins over older reports of that operation. A newer active operation remains visible.
  const showReport = rollCallActive(report?.phase) && (!track || (!rollCallActive(result?.phase) && report!.request_id !== track));
  const current = showReport ? report : (result ?? report);
  const currentID = showReport ? report?.request_id : (track ?? current?.request_id);
  const phase = current?.phase;
  const running = rollCallActive(phase) || Boolean(track && !result?.phase);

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

  const unconfirmed = running && (unreachable || (closing && phase !== "stopping"));
  const status = rollCallStatus({ phase, reason: current?.reason, busy, unconfirmed, closing, zh });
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
