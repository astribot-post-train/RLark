import { useCallback, useEffect, useRef, useState } from "react";
import { stationsApi, type RobotRollCallPhase, type RobotRollCallResult } from "../api.js";
import { bilingual } from "../i18n.js";
import { randomUUID } from "../lib/randomUUID.js";
import { robotPowerNote } from "../lib/robotPower.js";
import {
  requestRollCall, rollCallActive, rollCallBlockReason, rollCallStatus, type RollCallRequestOutcome,
} from "../lib/robotRollCall.js";

interface RollCallRobot { node: string; namespace: string; uid: string; powerNote?: string; zh: boolean }

// What this page knows of the roll call it asked for.
interface PageRequest {
  // The operation it follows; none before a press and after a refusal.
  id?: string;
  // The last press was to end the roll call.
  closing: boolean;
  sending: boolean;
  // The last question to the robot got no receipt.
  unreachable: boolean;
  // The robot's last receipt, or why the press was refused.
  reply?: RobotRollCallResult;
}

const noRequest: PageRequest = { closing: false, sending: false, unreachable: false };

// Watches direct receipts while the local operation is outstanding; other consoles read the same phase via Node updates.
// onReply gets the robot's receipt, or nothing when the robot could not be asked.
function useRollCallPoller({ node, namespace, uid }: RollCallRobot, { id, sending, phase, onReply }: {
  id?: string; sending: boolean; phase?: RobotRollCallPhase; onReply: (reply?: RobotRollCallResult) => void;
}) {
  useEffect(() => {
    if (!id || sending || phase === "closed" || phase === "failed") return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const [reply] = await stationsApi.robotRollCall(
          { name: node, namespace, node_uid: uid },
          "roll_call_status",
          id,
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
  }, [node, namespace, uid, id, sending, phase, onReply]);
}

type Report = NonNullable<ReturnType<typeof robotPowerNote>["roll_call"]>;

// The roll call to show, from the robot's own report and this page's request. A completed receipt wins over older
// reports of that operation; a newer active operation remains visible.
function currentRollCall(report: Report | undefined, { id, reply }: PageRequest) {
  const followsOwn = id !== undefined && (rollCallActive(reply?.phase) || report?.request_id === id);
  if (rollCallActive(report?.phase) && !followsOwn) return { ...report, running: true };
  const { phase, reason, request_id } = reply ?? report ?? {};
  // The robot may have taken a request it has not answered yet.
  const unanswered = id !== undefined && !reply?.phase;
  return { phase, reason, request_id: id ?? request_id, running: unanswered || rollCallActive(phase) };
}

// What is left of a request once the Gateway answered it.
function answered(sent: PageRequest, robot: RollCallRobot, outcome: RollCallRequestOutcome): PageRequest {
  switch (outcome.kind) {
    case "denied":
      return {
        ...noRequest,
        reply: { name: robot.node, namespace: robot.namespace, status: outcome.status, reason: outcome.text, phase: "failed" },
      };
    case "cleared":
      return { ...noRequest, reply: outcome.reply };
    case "unconfirmed":
      // The robot may have taken the command even if the server's answer was lost.
      return { ...sent, sending: false, unreachable: true };
    case "accepted":
      return { ...sent, sending: false, reply: outcome.reply };
  }
}

// The roll call of one robot: where it stands, from this page's receipts and the robot's own report, and the press
// that starts or stops it.
function useRollCall(robot: RollCallRobot, startBlock: string) {
  const { node, namespace, uid, powerNote, zh } = robot;
  const observed = robotPowerNote(powerNote).roll_call;
  const report = observed?.node_uid === uid ? observed : undefined;
  const [request, setRequest] = useState(noRequest);
  const pressed = useRef(false);

  const onReply = useCallback((reply?: RobotRollCallResult) => {
    setRequest((current) => (reply?.phase ? { ...current, unreachable: false, reply } : { ...current, unreachable: true }));
  }, []);
  useRollCallPoller(robot, { id: request.id, sending: request.sending, phase: request.reply?.phase, onReply });

  const { phase, reason, request_id: currentID, running } = currentRollCall(report, request);

  const change = async () => {
    if (pressed.current || (!running && startBlock)) return;
    const id = running ? currentID : randomUUID();
    if (!id) return;
    pressed.current = true;
    const sent = { id, closing: running, sending: true, unreachable: false, reply: running ? request.reply : undefined };
    setRequest(sent);
    const outcome = await requestRollCall({ name: node, namespace, node_uid: uid }, running, id, zh);
    setRequest(answered(sent, robot, outcome));
    pressed.current = false;
  };

  const { closing, sending, unreachable } = request;
  const closeUnseen = closing && phase !== "stopping";
  const unconfirmed = running && (unreachable || closeUnseen);
  const status = rollCallStatus({ phase, reason, sending, unconfirmed, closing, zh });
  return { running, sending, status, alert: unreachable || phase === "failed", change };
}

export function RobotRollCall({ number, blocked, ...robot }: RollCallRobot & { number?: string; blocked?: string }) {
  const { uid, powerNote, zh } = robot;
  const t = bilingual(zh);
  const startBlock = rollCallBlockReason({ blocked, powerNote, uid, number, zh });
  const { running, sending, status, alert, change } = useRollCall(robot, startBlock);
  const refused = running ? "" : startBlock;
  return (
    <>
      <button
        type="button"
        className={`station-tile-action${running ? " is-call is-active" : ""}`}
        aria-pressed={running}
        disabled={sending || Boolean(refused)}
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
