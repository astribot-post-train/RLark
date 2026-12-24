import type { ZhEn } from "../i18n.js";
import type { NodeRestartOutstanding } from "./nodeRestart.js";

// What the page says of a whole-machine restart that it refuses, asks for or stops following.

export const identityMismatch = (recorded: string, observed?: string): ZhEn => [
  `管理 Node 的 UID（${observed || "未上报"}）与场站记录的 ${recorded || "（空）"} 不一致；这台机器可能已经更换，请到现场核对并重新入网，不能按旧身份重启。`,
  `The management Node's UID (${observed || "not reported"}) does not match the station record's ${recorded || "(empty)"}; the machine may have been replaced. Check it on site and enroll it again instead of restarting under the old identity.`,
];

export const restartOutstanding = ({ request, phase, why }: NodeRestartOutstanding): ZhEn => [
  `节点上已有未完成的重启请求 ${request}（${phase}）${why && `：${why}`}。等它结束后再提交新的请求，避免无人跟踪的排队重启。`,
  `The Node already carries an unfinished restart request ${request} (${phase})${why && `: ${why}`}. Wait for it to finish before asking again, so no untracked restart is queued.`,
];

export const nodeUnreadable = (node: string, { message }: Error): ZhEn => [
  `读不到管理 Node ${node}，无法确认这台机器：${message}`,
  `The management Node ${node} cannot be read, so this machine cannot be confirmed: ${message}`,
];

export const changedSinceRead: ZhEn = [
  "节点在这次提交前已被其他请求修改（409）。请重新检测，确认没有别人正在重启这台机器后再提交；本次不会自动重试写入。",
  "The Node changed before this submission (409). Re-check, confirm nobody else is restarting this machine, then submit again; the write is not retried automatically.",
];

export const restartSubmitted = (node: string, requestID: string): ZhEn => [
  `已写入整机重启请求 ${requestID}（${node}）。急停、故障或其他维护会让它排队，节点配置不成立时会被拒绝；卡片会显示等待、重启中或已重启。`,
  `The restart request ${requestID} is written for ${node}. An emergency stop, a fault or another maintenance holds it back, and a node profile that does not hold refuses it; the card shows waiting, restarting, or restarted.`,
];

export const replacedMeanwhile = (recorded: string, observed?: string): ZhEn => [
  `观察期间管理 Node 的 UID（${observed || "未上报"}）与记录绑定的 ${recorded} 不一致，这台机器可能已被替换；不再把它的记录当作原机器人。`,
  `The management Node's UID (${observed || "not reported"}) no longer matches the record's ${recorded}; the machine may have been replaced, so its records are no longer attributed to the original robot.`,
];

export const overtakenBy = (request: string): ZhEn => [
  `节点上的重启请求已变为 ${request}，这次请求不再有结果`,
  `The Node's restart request changed to ${request}; this request will not be carried out`,
];
