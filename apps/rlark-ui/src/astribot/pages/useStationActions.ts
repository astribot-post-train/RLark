import { useState, type Dispatch, type SetStateAction } from "react";
import { nodesApi } from "../../backend";
import type { CRDNode } from "../../types";
import type { StationItem } from "../api";
import { confirmInPage } from "../components/ConfirmDialog";
import { useNodeRestart } from "../components/useNodeRestart";
import { useRobotPower } from "../components/useRobotPower";
import { useRobotRejoin } from "../components/useRobotRejoin";
import { bilingual } from "../i18n";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import { robotPowerAfter, robotPowerDesired, type RobotPowerAction } from "../lib/robotPower.js";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import { indexNodes, keyOf } from "../lib/stationKeys";
import { useStationRecordActions } from "./useStationRecordActions";

// Power requests followed on the page's own Nodes. The public inventory holds none, so nothing is read there.
function usePagePower({
  zh,
  load,
  publicInventory,
  setNodesByKey,
}: {
  zh: boolean;
  load: () => Promise<void>;
  publicInventory: boolean;
  setNodesByKey: Dispatch<SetStateAction<Record<string, CRDNode>>>;
}) {
  const observeRobotPower = async (targets: { key: string; node: string; namespace: string }[]) => {
    const nodes: Record<string, CRDNode> = {};
    await Promise.all(
      targets.map(async (target) => {
        try {
          nodes[target.key] = await nodesApi.get(target.node, { namespace: target.namespace });
        } catch {
          // Unreadable now; the bounded observation tries again on its next tick.
        }
      }),
    );
    setNodesByKey((current) => ({ ...current, ...nodes }));
    return nodes;
  };

  const refreshRobotPowerNodes = async () => {
    const nodes = indexNodes(await nodesApi.list());
    setNodesByKey(nodes);
    return nodes;
  };

  return useRobotPower(
    zh,
    load,
    publicInventory ? undefined : { observe: observeRobotPower },
    publicInventory ? {} : { onCoalescedRefresh: refreshRobotPowerNodes },
  );
}

function restartWarning(name: string, zh: boolean) {
  return bilingual(zh)(
    `整机重启 ${name}？\n\n这会写入一次性 Node 标签 rlark.io/restart-request：robot tuner 会停驱动、下电并重启整机一次；节点只差 kubelet 重启（node-profile-state 为 kubelet-restart-required）时只重启 kubelet，不下电。正在使用它的 Run 会立即被打断，不等它结束，手臂会落下。急停、故障或正在做的另一项维护会让请求等待，节点配置不符会拒绝。\n\n请确认现场有人、机器人周围安全、急停可及；重启完成前不要下发其他动作。`,
    `Restart the whole machine ${name}?\n\nThis writes the one-shot Node label rlark.io/restart-request: the robot's tuner stops the driver, powers off and reboots the machine once (only kubelet, without powering off, when the node profile is kubelet-restart-required). A Run that is using the robot is interrupted at once, not waited for, and the arms sink. An emergency stop, a fault or another maintenance in progress holds the request back, and a node profile that does not hold refuses it.\n\nMake sure someone is on site, the robot's surroundings are safe, and its emergency stop is reachable; send no other action until it finishes.`,
  );
}

export function useStationActions({
  nodesByKey,
  setNodesByKey,
  publicInventory,
  load,
  onJoin,
  ...stations
}: Parameters<typeof useRobotRejoin>[0] & {
  nodesByKey: Record<string, CRDNode>;
  setNodesByKey: Dispatch<SetStateAction<Record<string, CRDNode>>>;
  publicInventory: boolean;
  load: () => Promise<void>;
  onJoin: (reissued?: IssuedNodeAdmission, sshJoin?: NodeJoinTarget) => void;
}) {
  const { clusters, zh, labelsOf } = stations;
  const records = useStationRecordActions({ clusters, nodesByKey, zh, load, onJoin });
  const power = usePagePower({ zh, load, publicInventory, setNodesByKey });
  const restart = useNodeRestart(zh, () => load());
  const rejoin = useRobotRejoin(stations);
  const [recheckKey, setRecheckKey] = useState("");

  const powerPress = (item: StationItem, action: RobotPowerAction, label: string) => {
    void power.set(
      [{ key: keyOf(item), node: item.metadata.name, namespace: item.metadata.namespace }],
      { desired: robotPowerAfter(action, robotPowerDesired(labelsOf(item))), action, label },
    );
  };

  const recheck = async (item: StationItem) => {
    if (recheckKey) return;
    setRecheckKey(keyOf(item));
    records.setActionError(undefined);
    try {
      await load();
    } finally {
      setRecheckKey("");
    }
  };

  const manualRobotRejoin = (item: StationItem) => {
    const cluster = clusterForStation(clusters, item.metadata.namespace);
    onJoin(undefined, { ...(cluster ? { clusterID: cluster.id } : {}), method: "machines" });
  };

  const restartPress = async (item: StationItem) => {
    if (restart.pending) return;
    const name = item.metadata.name;
    const message = restartWarning(name, zh);
    if (!(await confirmInPage(message, bilingual(zh)("整机重启", "Restart"), zh))) return;
    restart.start({
      key: keyOf(item),
      node: name,
      namespace: item.metadata.namespace,
      nodeUID: item.spec.nodeUID,
    });
  };

  return {
    ...records,
    ...rejoin,
    recheckKey,
    power,
    restart,
    powerPress,
    recheck,
    manualRobotRejoin,
    restartPress,
  };
}
