import type { CRDNode } from "../../types";
import type { Machine } from "./siteNodeDisplay.js";

// Who holds a robot (the Node label rlark.io/robot-holder) and who is to (its Machine, which only an administrator
// reads): a robot passes between its vendor's software and RLark by the Gateway's robot-holder API.
export type RobotHolder = "vendor" | "rlark";

export interface RobotHolderState {
  holder: RobotHolder;
  desired: RobotHolder;
  phase: "settled" | "changing" | "stopped";
  text: string;
}

// What runs now, by the last stage station-controller completed of a takeover and of a return.
const takeover: Record<string, [string, string]> = {
  "": ["检查遥操作，关驱动、下电", "Checking teleoperation, powering off"],
  Idle: ["检查机器", "Checking the machine"],
  Preflight: ["放行上联", "Opening the uplink"],
  Uplink: ["发送安装包", "Sending the installer"],
  Push: ["安装节点组件", "Installing the node"],
  Install: ["等节点就绪", "Waiting for the node"],
  VerifyNode: ["等节点登记", "Waiting for its record"],
  VerifyRLark: ["等机器人插件就绪（含重启）", "Waiting for the robot's Addon (it restarts)"],
  VerifyAddons: ["收尾", "Finishing"],
};
const giveBack: Record<string, [string, string]> = {
  "": ["登录检查", "Logging in"],
  Reach: ["检查节点", "Checking the node"],
  Preflight: ["关驱动、下电", "Powering off"],
  PowerOff: ["排空任务", "Draining"],
  Drain: ["退出集群", "Leaving the cluster"],
  Reset: ["删除节点", "Removing the node"],
  DeleteNode: ["撤掉 RLark 的组件", "Taking back what RLark placed"],
  Release: ["准备隧道", "Preparing the tunnel"],
  Push: ["恢复隧道", "Restoring the tunnel"],
  Install: ["重启机器人", "Restarting the robot"],
};

export function robotHolderState(node: CRDNode, machine: Machine | undefined, zh: boolean): RobotHolderState | undefined {
  const label = node.metadata.labels?.["rlark.io/robot-holder"];
  if (label !== "vendor" && label !== "rlark") return undefined;
  const desired = machine?.holder ?? label;
  if (machine?.phase === "Admitted" && machine.problem) {
    return { holder: label, desired, phase: "stopped", text: `${desired === "rlark" ? (zh ? "接管停住" : "Takeover stopped") : (zh ? "归还停住" : "Return stopped")}${machine.message ? (zh ? "：" : ": ") + machine.message.replace("the vendor's software has the robot: ", "") : ""}` };
  }
  if (machine?.phase === "Admitted" || desired !== label) {
    const step = (desired === "rlark" ? takeover : giveBack)[machine?.join?.stage ?? ""];
    return { holder: label, desired, phase: "changing", text: `${desired === "rlark" ? (zh ? "接管中" : "Taking over") : (zh ? "归还中" : "Returning")}${step ? " · " + step[zh ? 0 : 1] : ""}` };
  }
  return { holder: label, desired, phase: "settled", text: label === "rlark" ? (zh ? "RLark 使用" : "RLark") : (zh ? "已归还厂商" : "Held by vendor") };
}

export function robotHolderConfirm(names: string[], holder: RobotHolder, zh: boolean): string {
  const list = names.join(zh ? "、" : ", ");
  if (holder === "rlark") {
    return zh
      ? `RLark 接管 ${list}？\n\n厂商遥操作在跑时会拒绝。\n会先关驱动（手臂慢慢落下）、等 5 秒、下电，再安装节点组件，机器人（Orin 和 x86）自动重启，之后保持下电。\n请确认机器人没人在用，现场有人守着急停。`
      : `Let RLark take over ${list}?\n\nIt is refused while the vendor's teleoperation runs. The driver is stopped, the arms sink, the motors go off; then the node is installed and the robot (Orin and x86) restarts; it stays powered off. Make sure nobody uses it and somebody is at its emergency stop.`;
  }
  return zh
    ? `把 ${list} 归还厂商？\n\n会排空上面的任务、关驱动、下电、撤掉 RLark 的组件，然后重启机器人（Orin 和 x86）。\n请确认现场有人守着急停。`
    : `Return ${list} to the vendor?\n\nIts jobs are drained, the robot is powered off, what RLark placed on it is taken back and it restarts (Orin and x86). Make sure somebody is at its emergency stop.`;
}
