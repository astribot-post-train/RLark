// What the operator can order a robot to do, how an order names its robot and how its outcome reads.
import type { RobotStation } from "./guestStation";

export type Action = "ready" | "powered" | "off" | "stop" | "restart";
export type Receipt = { status: number; reason: string };
export type TargetRequest = { cluster_id: string; name: string; node_uid: string; request_id: string };
export type TrackedOperation = { target: TargetRequest; action: string; state: string };

export function requestTarget(target: RobotStation, id: string): TargetRequest {
  return { cluster_id: target.spec.clusterID, name: target.metadata.name, node_uid: target.spec.nodeUID, request_id: id };
}

export const finalStates = new Set([
  "completed", "stopped", "failed", "refused", "expired", "target-changed", "observation-timeout",
]);
export const statusText: Record<string, string> = {
  queued: "已入队",
  delivered: "已派发，等待设备反馈",
  moving: "回位中",
  stopping: "正在停止",
  completed: "设备已确认完成",
  stopped: "设备已停止",
  failed: "设备执行失败",
  refused: "设备拒绝",
  expired: "指令已过期",
  "target-changed": "节点已更换或离线",
  "observation-timeout": "未收到设备结果",
};
// Why the server did not take one robot's command, by the reason it gives.
export const refusalText: Record<string, string> = {
  "station target no longer matches the requested robot": "机器人已更换、未登记或归厂商使用",
  "station operations unavailable": "操作服务暂时不可用",
  "request ID already used for a different command": "请求编号已被另一条指令占用",
};
export const actionLabels: Record<Action, string> = {
  ready: "上电并启动驱动",
  powered: "保持上电并关闭驱动",
  off: "关闭驱动并下电",
  stop: "停止回位",
  restart: "整机重启",
};
