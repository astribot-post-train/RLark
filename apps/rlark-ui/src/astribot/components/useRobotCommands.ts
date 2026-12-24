import { useEffect, useState } from "react";
import { stationsApi, type StationItem } from "../api";
import { bilingual } from "../i18n";
import { robotPoseDesired } from "../lib/robotPose";
import { robotRepair } from "../lib/robotRepair";

// What was last written to the Node, shown until the Node itself reports something new.
function useSentValue(reported: string) {
  const [sent, setSent] = useState<string>();
  const [pending, setPending] = useState(false);
  useEffect(() => setSent(undefined), [reported]);
  return { sent, setSent, pending, setPending };
}

type Command = ReturnType<typeof useSentValue>;

// Sends a card's commands, with one receipt for the last of them.
function useCommandReceipt() {
  const [receipt, setReceipt] = useState("");
  const [failed, setFailed] = useState(false);
  const send = async (
    command: Command,
    value: string,
    write: () => Promise<unknown>,
    text: { sent: string; failed: string },
  ) => {
    command.setPending(true);
    setReceipt("");
    setFailed(false);
    try {
      await write();
      command.setSent(value);
      setReceipt(text.sent);
    } catch (reason) {
      command.setSent(undefined);
      setFailed(true);
      // A failure answered without a body and a status text has no message.
      setReceipt((reason as Error).message || text.failed);
    } finally {
      command.setPending(false);
    }
  };
  return { receipt, failed, send };
}

// The two commands a card writes to its Node: the locate call (rlark.io/robot-call) and the
// desired pose (rlark.io/robot-pose=home.<when>).
export function useRobotCommands(
  station: StationItem,
  labels: Record<string, string> | undefined,
  annotations: Record<string, string> | undefined,
  zh: boolean,
) {
  const t = bilingual(zh);
  const { name, namespace } = station.metadata;
  const { receipt, failed, send } = useCommandReceipt();

  const nodeCall = annotations?.["rlark.io/robot-call"] ?? "";
  const repairPhase = robotRepair(annotations?.["rlark.io/repair"])?.phase;
  const call = useSentValue(`${nodeCall}/${repairPhase}`);
  // The robot also calls by itself once its repair pipeline gave up; ending the call at RLark
  // (on, then off, which the power service reads as acknowledged) quiets it.
  const repairCalling = repairPhase === "called";
  const calling = (call.sent ?? nodeCall) === "true" || (call.sent === undefined && repairCalling);
  const toggleCall = () => {
    const write = async () => {
      if (calling && repairCalling && nodeCall !== "true") {
        await stationsApi.setRobotCall(name, namespace, true);
      }
      await stationsApi.setRobotCall(name, namespace, !calling);
    };
    return send(call, calling ? "" : "true", write, {
      sent: calling ? t("呼叫已停止", "Locate call stopped") : t("呼叫已发出", "Locate call sent"),
      failed: t("呼叫失败", "Locate call failed"),
    });
  };

  const nodePose = robotPoseDesired(labels);
  const pose = useSentValue(nodePose);
  const wantsHome = (pose.sent ?? nodePose) === "home";
  const toggleHome = () => {
    const next = wantsHome ? "" : "home";
    return send(pose, next, () => stationsApi.setRobotPose(name, namespace, next), {
      sent: wantsHome ? t("已取消期望回位", "Desired home cleared") : t("期望回位已保存", "Desired home saved"),
      failed: t("期望姿态保存失败", "Desired pose was not saved"),
    });
  };

  return {
    calling, callPending: call.pending, toggleCall,
    wantsHome, homePending: pose.pending, toggleHome,
    receipt, failed,
  };
}
