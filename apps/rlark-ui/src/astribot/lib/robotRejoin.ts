import { bilingual, type ZhEn } from "../i18n.js";
import { joinStageLabel } from "./nodeJoin.js";
import type { NodeAdmission } from "./siteNodeDisplay.js";

// What the console can honestly do for an offline robot. A robot is admitted through a Machine and its NodeClass
// (station-controller starts a NodeOperation with the class's stored credentials); it is never joined through the
// Gateway's Server-only SSH NodeJoin path. Once it has joined, the card may submit
// POST /api/v1/station/machines/{name}/rejoin for that Machine and then follow the returned NodeOperation.
// This module only classifies what the page already sees: joined-offline may submit; every other kind must not, and
// its message says why.
export type RobotRejoinKind =
  | "no-data"
  | "identity-conflict"
  | "server-record"
  | "no-admission"
  | "joined-offline"
  | "join-stopped"
  | "pending"
  | "expired";

export interface RobotRejoinAssessment {
  kind: RobotRejoinKind;
  message: string;
}

type RejoinAdmission = Pick<
  NodeAdmission,
  "state" | "reason" | "self_healed" | "join_phase" | "join_stage"
>;

export interface RobotRejoinInput {
  zh: boolean;
  stationPhase: string;
  identityVerified?: string;
  siteDataState: "loading" | "ready" | "unavailable";
  admission?: RejoinAdmission;
}

const siteDataTexts: Record<"loading" | "unavailable", ZhEn> = {
  // Loading is unknown too: judging it as "no admission" would be a confident wrong answer.
  loading: [
    "场站与入网记录还在加载，暂时无法判断恢复方式；请稍后重新接入或点“重新检测”。机器人离线时，控制台没有可安全触发的远程重连命令。",
    "The site data and admission records are still loading, so the recovery path is not known yet; try Rejoin or Re-check again shortly. While a robot is offline, the console has no safe remote reconnect command.",
  ],
  unavailable: [
    "读不到场站与入网记录，无法判断恢复方式；请先重新检测或检查 Station API。机器人离线时，控制台没有可安全触发的远程重连命令。",
    "The site data and admission record cannot be read, so the recovery path is unknown; re-check or check Station API first. While a robot is offline, the console has no safe remote reconnect command.",
  ],
};

const identityConflictText: ZhEn = [
  "场站记录与当前上报的节点身份不一致。不能按旧配置自动重连；请现场核对这台机器人，确认后在“加入节点 → 扫描发现”重新入网，或删除记录。",
  "The station record and the reporting Node disagree on identity. The old configuration is not used to reconnect automatically; check the robot on site, then rejoin it from Add node → Scan for machines, or delete the record.",
];

const noAdmissionText: ZhEn = [
  "没有这台机器人的入网记录，控制台没有可复用的自动重连配置。机器人应通过“加入节点 → 扫描发现”或“入网码”重新入网。",
  "There is no admission record for this robot, so the console has no stored configuration to reconnect with. Join it from Add node → Scan for machines, or with a join code.",
];

function serverRecordText({ join_phase, join_stage }: RejoinAdmission): ZhEn {
  const [zhStage, enStage] = join_stage
    ? [`第「${joinStageLabel(join_stage, "zh")}」步`, `stage ${joinStageLabel(join_stage, "en")}`]
    : ["未知步骤", "an unknown stage"];
  return [
    `这台机器人有一条 SSH 入网记录（${join_phase}，${zhStage}），但 SSH 入网只支持 Server，不适用于机器人。不要使用该入口；请通过“加入节点 → 扫描发现”或“入网码”入网。`,
    `This robot has an SSH join record (${join_phase}, ${enStage}), but SSH join only supports Server machines and does not apply to robots. Do not use that entry; join it from Add node → Scan for machines, or with a join code.`,
  ];
}

function joinStoppedText(admission: RejoinAdmission): ZhEn {
  const { reason } = admission;
  const [zhWhy, enWhy] = reason ? [`原因：${reason}。`, `Reason: ${reason}.`] : ["", ""];
  return [
    `机器人的入网已兑换但还没完成。${zhWhy}它走 Machine 与 NodeClass 入网，机型凭据保存在 AstriGuard，不需要在这里输入口令；但重新发起会新建一次接入，不能当成幂等重连盲目触发。请到“加入节点 → 扫描发现”按机器行里的问题处理后重新加入，或在入网记录里重发入网码。`,
    `The robot's join was redeemed but did not finish. ${enWhy}It joins through a Machine and its NodeClass, whose credentials AstriGuard already stores, so no password is entered here; but asking again starts a new join and must not be treated as an idempotent reconnect. Fix the problem shown on the machine row in Add node → Scan for machines and join it again, or reissue its join code from the admission records.`,
  ];
}

const pendingText: ZhEn = [
  "入网码还没有被机器人执行。请在入网记录里重发入网码，或到“加入节点 → 入网码/扫描发现”重新发起；控制台不能代替机器执行入网命令。",
  "The robot has not run its join code yet. Reissue the code from the admission records, or start again from Add node → Join code / Scan for machines; the console cannot run the join command on the machine.",
];

const expiredText: ZhEn = [
  "入网码已过期或作废。请在入网记录里重发入网码，或到“加入节点 → 扫描发现/入网码”重新发起；控制台不能代替机器执行入网命令。",
  "The join code expired or was revoked. Reissue it from the admission records, or start again from Add node → Scan for machines / Join code; the console cannot run the join command on the machine.",
];

function healedText(admission: RejoinAdmission): ZhEn {
  const healed = admission.self_healed;
  return healed
    ? [` AstriGuard 已自动处理过：${healed}。`, ` AstriGuard already corrected this by itself: ${healed}.`]
    : ["", ""];
}

// The manual entry for every robot case is the Add node page's machine workspace (Scan discovery), where the
// Machine's own problem is shown and the class credentials RLark already stores are used; the join-code path is
// offered there too. The card never opens the Server SSH form for a robot.
export function assessRobotRejoin(input: RobotRejoinInput): RobotRejoinAssessment {
  const { siteDataState, admission } = input;
  const t = bilingual(input.zh);
  if (siteDataState !== "ready") return { kind: "no-data", message: t(...siteDataTexts[siteDataState]) };
  if (input.stationPhase === "Conflict" || input.identityVerified === "False")
    return { kind: "identity-conflict", message: t(...identityConflictText) };
  if (!admission) return { kind: "no-admission", message: t(...noAdmissionText) };
  // A NodeJoin is the Server-only SSH join, whose form does not ask what the machine is. One on a robot means the wrong
  // entry was used; the card reports it instead of driving it further.
  if (admission.join_phase) return { kind: "server-record", message: t(...serverRecordText(admission)) };
  const healed = t(...healedText(admission));
  switch (admission.state) {
    case "Joined":
      return { kind: "joined-offline", message: "" };
    case "Redeemed":
      return { kind: "join-stopped", message: t(...joinStoppedText(admission)) + healed };
    case "Pending":
      return { kind: "pending", message: t(...pendingText) + healed };
    case "Expired":
      return { kind: "expired", message: t(...expiredText) + healed };
  }
}
