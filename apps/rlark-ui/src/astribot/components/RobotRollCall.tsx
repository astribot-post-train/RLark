import { useEffect, useRef, useState } from "react";
import { ApiError } from "../../api.js";
import {
  stationsApi,
  type RobotRollCallPhase,
  type RobotRollCallResult,
} from "../api.js";
import { robotReasonLabel } from "../lib/robotPose.js";
import { robotPowerNote } from "../lib/siteNodeDisplay.js";

const phaseText: Record<RobotRollCallPhase, [string, string]> = {
  homing: ["回位中", "Returning home"],
  nodding: ["点头中", "Nodding"],
  answering: ["点名中", "Answering roll call"],
  stopping: ["正在关闭", "Closing roll call"],
  stop_unconfirmed: ["关闭未确认", "Closure unconfirmed"],
  closed: ["已关闭", "Roll call closed"],
  failed: ["点名失败", "Roll call failed"],
};

const active = (phase?: RobotRollCallPhase) =>
  Boolean(phase && phase !== "closed" && phase !== "failed");

// Each guard keeps its own sentence. The button title and the note under it
// both use this, so a gray roll call says which check failed.
export function rollCallBlockReason({
  blocked,
  powerNote,
  uid,
  number,
  zh,
}: {
  blocked?: string;
  powerNote?: string;
  uid?: string;
  number?: string;
  zh: boolean;
}): string {
  if (blocked) return blocked;
  if (!uid) return zh ? "缺少节点 UID" : "Missing node UID";
  if (!number) return zh ? "缺少机器人编号" : "Missing robot number";
  const reported = robotPowerNote(powerNote).roll_call;
  if (reported == null) {
    return zh ? "点名能力未上报" : "Roll call capability was not reported";
  }
  if (reported.available !== true) {
    return zh ? "点名能力不可用" : "Roll call capability is unavailable";
  }
  return "";
}

export type RollCallRequestOutcome =
  | { kind: "denied"; status: number; text: string }
  | { kind: "unconfirmed" }
  | { kind: "cleared"; reply: RobotRollCallResult }
  | { kind: "accepted"; reply: RobotRollCallResult };

function denialText(message: string | undefined, zh: boolean) {
  return message || (zh ? "授权拒绝" : "Authorization denied");
}

// Start posts action roll_call; an active roll call posts roll_call_stop.
// 401 and 403 are a refusal to show, including a per-robot status inside HTTP 200.
export async function requestRollCall(
  robot: { name: string; namespace: string; node_uid: string },
  running: boolean,
  requestID: string,
  zh: boolean,
): Promise<RollCallRequestOutcome> {
  try {
    const [reply] = await stationsApi.robotRollCall(
      robot,
      running ? "roll_call_stop" : "roll_call",
      requestID,
      AbortSignal.timeout(8000),
    );
    if (!reply) return { kind: "unconfirmed" };
    if (reply.status === 401 || reply.status === 403) {
      return { kind: "denied", status: reply.status, text: denialText(reply.reason, zh) };
    }
    if (!running && !reply.phase && reply.status !== 504) return { kind: "cleared", reply };
    if (!reply.phase) return { kind: "unconfirmed" };
    return { kind: "accepted", reply };
  } catch (error) {
    if (error instanceof ApiError && (error.status === 401 || error.status === 403)) {
      return { kind: "denied", status: error.status, text: denialText(error.message, zh) };
    }
    return { kind: "unconfirmed" };
  }
}

function newID() {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6] & 15) | 64;
  bytes[8] = (bytes[8] & 63) | 128;
  const hex = Array.from(bytes, (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
  return [
    hex.slice(0, 8),
    hex.slice(8, 12),
    hex.slice(12, 16),
    hex.slice(16, 20),
    hex.slice(20),
  ].join("-");
}

export function RobotRollCall({
  node,
  namespace,
  uid,
  number,
  powerNote,
  blocked,
  zh,
}: {
  node: string;
  namespace: string;
  uid: string;
  number?: string;
  powerNote?: string;
  blocked?: string;
  zh: boolean;
}) {
  const observed = robotPowerNote(powerNote).roll_call;
  const report = observed?.node_uid === uid ? observed : undefined;
  const [result, setResult] = useState<RobotRollCallResult>();
  const [track, setTrack] = useState<string>();
  const [busy, setBusy] = useState<"start" | "stop">();
  const [closing, setClosing] = useState(false);
  const [unreachable, setUnreachable] = useState(false);
  const click = useRef(false);

  // Watch direct receipts while the local operation is outstanding. Other consoles read the same phase via Node updates.
  useEffect(() => {
    if (
      !track ||
      busy ||
      result?.phase === "closed" ||
      result?.phase === "failed"
    )
      return;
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
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [node, namespace, uid, track, busy, result?.phase]);

  // A completed local receipt wins over older reports of that operation. A newer active operation remains visible.
  const showReport =
    active(report?.phase) &&
    (!track || (!active(result?.phase) && report?.request_id !== track));
  const current = showReport ? report : (result ?? report);
  const currentID = showReport
    ? report?.request_id
    : (track ?? current?.request_id);
  const running = active(current?.phase) || Boolean(track && !result?.phase);
  const startBlock = rollCallBlockReason({ blocked, powerNote, uid, number, zh });
  const phase = current?.phase;
  const uncertain = zh ? "关闭未确认" : "Closure unconfirmed";
  let status = phase ? phaseText[phase]?.[zh ? 0 : 1] : "";
  if (busy)
    status =
      busy === "stop"
        ? zh
          ? "正在关闭"
          : "Closing roll call"
        : zh
          ? "正在开启"
          : "Starting roll call";
  else if (running && (unreachable || (closing && phase !== "stopping")))
    status = closing
      ? uncertain
      : zh
        ? "点名状态未确认"
        : "Roll call state unconfirmed";
  else if (current?.reason && current.reason !== "stop") {
    const reason =
      current.reason === "roll_call_unavailable"
        ? zh
          ? "点名能力不可用"
          : "Roll call capability is unavailable"
        : robotReasonLabel(current.reason, zh);
    status = [status, reason].filter(Boolean).join(" · ");
  }

  async function change() {
    if (click.current || (!running && startBlock)) return;
    click.current = true;
    try {
      const id = running ? currentID : newID();
      if (!id) return;
      setBusy(running ? "stop" : "start");
      setClosing(running);
      setTrack(id);
      setUnreachable(false);
      if (!running) setResult(undefined);
      const outcome = await requestRollCall(
        { name: node, namespace, node_uid: uid },
        running,
        id,
        zh,
      );
      if (outcome.kind === "denied") {
        setTrack(undefined);
        setClosing(false);
        setUnreachable(false);
        setResult({
          name: node,
          namespace,
          status: outcome.status,
          reason: outcome.text,
          phase: "failed",
        });
      } else if (outcome.kind === "unconfirmed") {
        // The robot may have taken the command even if the server's answer was lost.
        setUnreachable(true);
      } else if (outcome.kind === "cleared") {
        setTrack(undefined);
        setResult(outcome.reply);
      } else {
        setResult(outcome.reply);
      }
    } finally {
      setBusy(undefined);
      click.current = false;
    }
  }

  return (
    <>
      <button
        type="button"
        className={`station-tile-action${running ? " is-call is-active" : ""}`}
        aria-pressed={running}
        disabled={Boolean(busy || (!running && startBlock))}
        title={running ? undefined : startBlock}
        onClick={() => {
          void change();
        }}
      >
        {running
          ? zh
            ? "关闭点名"
            : "End roll call"
          : zh
            ? "点名"
            : "Roll call"}
      </button>
      {!running && startBlock ? (
        <small className="station-tile-action-note" role="status">
          {startBlock}
        </small>
      ) : (
        status && (
          <small
            className="station-tile-action-note"
            role={unreachable || phase === "failed" ? "alert" : "status"}
          >
            {status}
          </small>
        )
      )}
    </>
  );
}
