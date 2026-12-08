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
  "": ["结束遥操作", "Ending teleoperation"],
  Resume: ["等节点就绪", "Waiting for the node"],
  Idle: ["检查机器", "Checking the machine"],
  Preflight: ["放行上联", "Opening the uplink"],
  Uplink: ["发送安装包", "Sending the installer"],
  Push: ["安装节点组件", "Installing the node"],
  Install: ["等节点就绪", "Waiting for the node"],
  VerifyNode: ["等节点登记", "Waiting for its record"],
  VerifyRLark: ["按节点规格重启 kubelet", "Restarting kubelet"],
  Settle: ["等机器人插件就绪", "Waiting for the robot's Addon"],
  VerifyAddons: ["收尾", "Finishing"],
};
const giveBack: Record<string, [string, string]> = {
  "": ["检查节点", "Checking the node"],
  Preflight: ["停节点组件", "Stopping the node"],
  Park: ["清理任务", "Draining"],
  Drain: ["退出集群", "Leaving the cluster"],
  DeleteNode: ["收尾", "Finishing"],
};

export function robotHolderState(
  node: CRDNode,
  machine: Machine | undefined,
  zh: boolean,
): RobotHolderState | undefined {
  const label = node.metadata.labels?.["rlark.io/robot-holder"];
  if (label !== "vendor" && label !== "rlark") return undefined;
  const desired = machine?.holder ?? label;
  if (machine?.phase === "Admitted" && machine.problem) {
    return {
      holder: label,
      desired,
      phase: "stopped",
      text: `${desired === "rlark" ? (zh ? "接管停住" : "Takeover stopped") : zh ? "归还停住" : "Return stopped"}${machine.message ? (zh ? "：" : ": ") + machine.message.replace("the vendor's software has the robot: ", "") : ""}`,
    };
  }
  if (machine?.phase === "Admitted" || desired !== label) {
    const step = (desired === "rlark" ? takeover : giveBack)[
      machine?.join?.stage ?? ""
    ];
    return {
      holder: label,
      desired,
      phase: "changing",
      text: `${desired === "rlark" ? (zh ? "接管中" : "Taking over") : zh ? "归还中" : "Returning"}${step ? " · " + step[zh ? 0 : 1] : ""}`,
    };
  }
  return {
    holder: label,
    desired,
    phase: "settled",
    text:
      label === "rlark"
        ? zh
          ? "RLark 使用"
          : "RLark"
        : zh
          ? "已归还厂商"
          : "Held by vendor",
  };
}

export function robotHolderConfirm(
  names: string[],
  holder: RobotHolder,
  zh: boolean,
): string {
  const list = names.join(zh ? "、" : ", ");
  if (holder === "rlark") {
    return zh
      ? `RLark 接管 ${list}？\n\n会结束正在开着的官方遥操作（归还时按原样再启动），请先确认没人在用。\n不动电源和驱动，不重启；第一次接管要先装节点组件，要几分钟。`
      : `Let RLark take over ${list}?\n\nThe vendor's teleoperation is ended (and started again when the robot is returned): make sure nobody uses it. The motors and the driver are left as they are and nothing restarts; the first takeover installs the node, which takes minutes.`;
  }
  return zh
    ? `把 ${list} 归还厂商？\n\n有任务占用时会拒绝。\n停掉 RLark 的节点组件，不动电源和驱动，不重启；接管前开着的官方遥操作会再启动。`
    : `Return ${list} to the vendor?\n\nIt is refused while a Run holds it. RLark's node is stopped; the motors and the driver are left as they are and nothing restarts; the vendor's teleoperation that was open is started again.`;
}

// A return that stopped because the robot does not answer can go on without it.
export const returnsOffline = (machine: Machine | undefined) =>
  machine?.holder === "vendor" && machine.phase === "Admitted" && ["NodeUnreachable", "EntryUnreachable"].includes(machine.problem ?? "");

export function robotOfflineReturnConfirm(name: string, zh: boolean): string {
  return zh
    ? `${name} 不应答，离线归还？\n\n马上从 RLark 移出、算作厂商的；机器人上要做的交接（停掉 RLark 的节点组件、再启动官方遥操作）记下来，机器人重新应答时自动做完。`
    : `${name} does not answer. Return it offline?\n\nIt leaves RLark and is the vendor's at once; the handover on the robot (RLark's node stopped, the vendor's teleoperation started again) is done by itself once it answers again.`;
}

// The Gateway's refusal of a change of hands (PUT nodes/{name}/robot-holder), in words.
export function robotHolderRefusal(message: string, zh: boolean): string {
  if (!zh) return message;
  const held = message.match(/^Run (\S+) holds the robot: end it first$/);
  if (held) return `被 ${held[1]} 占用，先结束它（集体回放或 Run）`;
  return (
    (
      {
        "the robot is changing hands already": "正在交接中，等它完成",
        "the robot did not join held by its vendor or by RLark":
          "没有归属记录，不能交接",
        "the robot changed meanwhile; try again": "机器人状态刚变了，再试一次",
        "no robot joined from the list of machines is this node":
          "机器列表里没有接入的这台机器人",
      } as Record<string, string>
    )[message] ?? message
  );
}
