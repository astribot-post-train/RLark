import { useEffect, useRef, useState } from "react";
import {
  stationsApi,
  type RobotRollCallPhase,
  type RobotRollCallResult,
} from "../api";
import { robotReasonLabel } from "../lib/robotPose";
import { robotPowerNote } from "../lib/siteNodeDisplay";
import { confirmInPage } from "./ConfirmDialog";

const phaseText: Record<RobotRollCallPhase, [string, string]> = {
  homing: ["回位中", "Returning home"],
  nodding: ["点头中", "Nodding"],
  turning_wrist: ["转动夹爪中", "Turning wrist"],
  answering: ["点名中", "Answering roll call"],
  stopping: ["正在关闭", "Closing roll call"],
  stop_unconfirmed: ["关闭未确认", "Closure unconfirmed"],
  closed: ["已关闭", "Roll call closed"],
  failed: ["点名失败", "Roll call failed"],
};

const active = (phase?: RobotRollCallPhase) =>
  Boolean(phase && phase !== "closed" && phase !== "failed");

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
  const mounted = useRef(false);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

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
  const unavailable = zh
    ? "机器人未报告点名能力"
    : "The robot has not reported roll call capability";
  const startBlock =
    blocked || (!observed?.available || !uid || !number ? unavailable : "");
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
        ? unavailable
        : robotReasonLabel(current.reason, zh);
    status = [status, reason].filter(Boolean).join(" · ");
  }

  async function change() {
    if (click.current || (!running && startBlock)) return;
    click.current = true;
    try {
      if (
        !running &&
        !(await confirmInPage(
          zh
            ? `点名 ${number}\n\n机器人会回 Home、点头并转动夹爪。请确认目标机器人周围净空，现场急停可触达。`
            : `Call ${number}\n\nThe robot will return home, nod, and turn its wrist. Confirm the area is clear and the emergency stop is reachable.`,
          zh ? "开启点名" : "Start roll call",
          zh,
          true,
        ))
      )
        return;
      if (!mounted.current) return;
      const id = running ? currentID : newID();
      if (!id) return;
      setBusy(running ? "stop" : "start");
      setClosing(running);
      setTrack(id);
      setUnreachable(false);
      if (!running) setResult(undefined);
      try {
        const [reply] = await stationsApi.robotRollCall(
          { name: node, namespace, node_uid: uid },
          running ? "roll_call_stop" : "roll_call",
          id,
          AbortSignal.timeout(8000),
        );
        if (!running && !reply.phase && reply.status !== 504) {
          setTrack(undefined);
          setResult(reply);
        } else if (!reply.phase) {
          setUnreachable(true);
        } else {
          setResult(reply);
        }
      } catch {
        // The robot may have taken the command even if the server's answer was lost.
        setUnreachable(true);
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
      {status && (
        <small
          className="station-tile-action-note"
          role={unreachable || phase === "failed" ? "alert" : "status"}
        >
          {status}
        </small>
      )}
    </>
  );
}
