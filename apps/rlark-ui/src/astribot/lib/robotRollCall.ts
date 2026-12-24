import { ApiError } from "../../api.js";
import { stationsApi, type RobotRollCallPhase, type RobotRollCallResult } from "../api.js";
import { bilingual } from "../i18n.js";
import { robotReasonLabel } from "./robotPose.js";
import { robotPowerNote } from "./robotPower.js";

const phaseText: Record<RobotRollCallPhase, [string, string]> = {
  homing: ["回位中", "Returning home"],
  nodding: ["点头中", "Nodding"],
  answering: ["点名中", "Answering roll call"],
  stopping: ["正在关闭", "Closing roll call"],
  stop_unconfirmed: ["关闭未确认", "Closure unconfirmed"],
  closed: ["已关闭", "Roll call closed"],
  failed: ["点名失败", "Roll call failed"],
};

const unavailable = (zh: boolean) => bilingual(zh)("点名能力不可用", "Roll call capability is unavailable");
export const rollCallActive = (phase?: RobotRollCallPhase) => Boolean(phase && phase !== "closed" && phase !== "failed");

// Each guard keeps its own sentence. The button title and the note under it
// both use this, so a gray roll call says which check failed.
export function rollCallBlockReason({ blocked, powerNote, uid, number, zh }: {
  blocked?: string; powerNote?: string; uid: string; number?: string; zh: boolean;
}): string {
  const t = bilingual(zh);
  if (blocked) return blocked;
  if (!uid) return t("缺少节点 UID", "Missing node UID");
  if (!number) return t("缺少机器人编号", "Missing robot number");
  const reported = robotPowerNote(powerNote).roll_call;
  if (reported == null) return t("点名能力未上报", "Roll call capability was not reported");
  if (reported.available !== true) return unavailable(zh);
  return "";
}

export type RollCallRequestOutcome =
  | { kind: "denied"; status: number; text: string }
  | { kind: "unconfirmed" }
  | { kind: "cleared"; reply: RobotRollCallResult }
  | { kind: "accepted"; reply: RobotRollCallResult };

function denialText(message: string | undefined, zh: boolean) {
  return message || bilingual(zh)("授权拒绝", "Authorization denied");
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
    if (reply.status === 401 || reply.status === 403) {
      return { kind: "denied", status: reply.status, text: denialText(reply.reason, zh) };
    }
    if (reply.phase) return { kind: "accepted", reply };
    // A start that timed out (504) may still have reached the robot; any other start without a phase did not.
    const notStarted = !running && reply.status !== 504;
    return notStarted ? { kind: "cleared", reply } : { kind: "unconfirmed" };
  } catch (error) {
    if (error instanceof ApiError && (error.status === 401 || error.status === 403)) {
      return { kind: "denied", status: error.status, text: denialText(error.message, zh) };
    }
    return { kind: "unconfirmed" };
  }
}

// What the note under the button says of a roll call: the request being sent, else what is not confirmed, else the
// robot's phase and why it is in it.
export function rollCallStatus({ phase, reason, busy, unconfirmed, closing, zh }: {
  phase?: RobotRollCallPhase; reason?: string; busy?: "start" | "stop"; unconfirmed: boolean; closing: boolean; zh: boolean;
}): string {
  const t = bilingual(zh);
  if (busy === "stop") return t(...phaseText.stopping);
  if (busy === "start") return t("正在开启", "Starting roll call");
  if (unconfirmed) return closing ? t(...phaseText.stop_unconfirmed) : t("点名状态未确认", "Roll call state unconfirmed");
  const said = phase && t(...phaseText[phase]);
  const why = reason === "roll_call_unavailable" ? unavailable(zh) : reason && reason !== "stop" && robotReasonLabel(reason, zh);
  return [said, why].filter(Boolean).join(" · ");
}
