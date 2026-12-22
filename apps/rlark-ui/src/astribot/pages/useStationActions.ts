import { useState, type Dispatch, type SetStateAction } from "react";
import { nodesApi } from "../../backend";
import type { ClusterSummary, CRDNode } from "../../types";
import { nodeAdmissionsApi, selfHealApi, type StationItem } from "../api";
import { confirmInPage } from "../components/ConfirmDialog";
import { useNodeRestart } from "../components/useNodeRestart";
import { useRobotPower } from "../components/useRobotPower";
import { useRobotRejoin } from "../components/useRobotRejoin";
import { bilingual } from "../i18n";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import { stationDeletable, stationHasNodeUIDConflict } from "../lib/nodeRemoval";
import { robotPowerAfter, robotPowerDesired, type RobotPowerAction } from "../lib/robotPower.js";
import type { IssuedNodeAdmission, NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import { indexNodes, keyOf } from "./useStationsData";

export function useStationActions({
  items,
  clusters,
  nodesByKey,
  setNodesByKey,
  siteDataState,
  siteDataStateOf,
  publicInventory,
  now,
  zh,
  load,
  onJoin,
  isRobotItem,
  siteNodeOf,
  admissionOf,
  labelsOf,
}: {
  items: StationItem[];
  clusters: ClusterSummary[];
  nodesByKey: Record<string, CRDNode>;
  setNodesByKey: Dispatch<SetStateAction<Record<string, CRDNode>>>;
  siteDataState: "loading" | "ready" | "unavailable";
  siteDataStateOf: (item: StationItem) => "loading" | "ready" | "unavailable";
  publicInventory: boolean;
  now: number;
  zh: boolean;
  load: () => Promise<void>;
  onJoin: (reissued?: IssuedNodeAdmission, sshJoin?: NodeJoinTarget) => void;
  isRobotItem: (item: StationItem) => boolean;
  siteNodeOf: (item: StationItem) => SiteNode | undefined;
  admissionOf: (item: StationItem) => NodeAdmission | undefined;
  labelsOf: (item: StationItem) => Record<string, string> | undefined;
}) {
  const t = bilingual(zh);
  const [deletePending, setDeletePending] = useState("");
  const [admissionPending, setAdmissionPending] = useState<{
    key: string;
    kind: "reissue" | "revoke";
  }>();
  const [actionError, setActionError] = useState<{ key: string; message: string }>();
  const [recheckKey, setRecheckKey] = useState("");

  const removeRecord = async (item: StationItem) => {
    const itemCluster = clusterForStation(clusters, item.metadata.namespace);
    const key = keyOf(item);
    const hasNode = key in nodesByKey;
    const uidConflict = stationHasNodeUIDConflict(item);
    if (deletePending || !itemCluster || !stationDeletable(item, hasNode)) return;
    const prompt = uidConflict
      ? t(
          `清除 ${item.metadata.name} 的旧场站登记？\n\n同名新节点会保留。`,
          `Clear the old enrollment for ${item.metadata.name}?\n\nThe replacement Node will be preserved.`,
        )
      : t(
          `删除场站节点记录 ${item.metadata.name}（节点 UID ${item.spec.nodeUID.slice(0, 8)}）？\n\n删除后不能恢复；这个名字的节点如果还在上报，会按新机器重新登记。`,
          `Delete the site node record ${item.metadata.name} (Node UID ${item.spec.nodeUID.slice(0, 8)})?\n\nIt cannot be brought back; a node of the name that still reports registers again as a new machine.`,
        );
    const confirmLabel = uidConflict ? t("清除", "Clear") : t("删除", "Delete");
    if (!(await confirmInPage(prompt, confirmLabel, zh))) return;
    setDeletePending(key);
    setActionError(undefined);
    try {
      if (uidConflict && item.metadata.uid) {
        await selfHealApi.forgetConflictingStation(
          item.metadata.name,
          itemCluster.id,
          item.metadata.uid,
        );
      } else if (!uidConflict) {
        await selfHealApi.deleteStation(item.metadata.name, itemCluster.id);
      }
      await load();
    } catch (reason) {
      setActionError({ key, message: (reason as Error).message });
    } finally {
      setDeletePending("");
    }
  };

  const actAdmission = async (item: StationItem, kind: "reissue" | "revoke") => {
    const itemCluster = clusterForStation(clusters, item.metadata.namespace);
    const key = keyOf(item);
    if (!itemCluster || admissionPending || deletePending === key) return;
    if (
      kind === "revoke" &&
      !(await confirmInPage(
        t(`作废 ${item.metadata.name} 的入网码？`, `Revoke the join code of ${item.metadata.name}?`),
        t("作废", "Revoke"),
        zh,
      ))
    ) {
      return;
    }
    setAdmissionPending({ key, kind });
    setActionError(undefined);
    try {
      if (kind === "reissue") {
        onJoin(await nodeAdmissionsApi.reissue(item.metadata.name, itemCluster.id));
      } else {
        await nodeAdmissionsApi.revoke(item.metadata.name, itemCluster.id);
      }
      await load();
    } catch (reason) {
      setActionError({ key, message: (reason as Error).message });
    } finally {
      setAdmissionPending(undefined);
    }
  };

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

  const power = useRobotPower(
    zh,
    load,
    publicInventory ? undefined : { observe: observeRobotPower },
    publicInventory ? {} : { onCoalescedRefresh: refreshRobotPowerNodes },
  );
  const restart = useNodeRestart(zh, () => load());
  const { rejoinNotice, rejoinTasks, submitRobotRejoin } = useRobotRejoin({
    items,
    clusters,
    siteDataState,
    siteDataStateOf,
    now,
    zh,
    isRobotItem,
    siteNodeOf,
    admissionOf,
    labelsOf,
  });

  const powerPress = (item: StationItem, action: RobotPowerAction, label: string) => {
    void power.set(
      [{ key: keyOf(item), node: item.metadata.name, namespace: item.metadata.namespace }],
      { desired: robotPowerAfter(action, robotPowerDesired(labelsOf(item))), action, label },
    );
  };
  const recheck = async (item: StationItem) => {
    if (recheckKey) return;
    setRecheckKey(keyOf(item));
    setActionError(undefined);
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
    const message = t(
      `整机重启 ${name}？\n\n这会写入一次性 Node 标签 rlark.io/restart-request：robot tuner 会停驱动、下电并重启整机一次；节点只差 kubelet 重启（node-profile-state 为 kubelet-restart-required）时只重启 kubelet，不下电。正在使用它的 Run 会立即被打断，不等它结束，手臂会落下。急停、故障或正在做的另一项维护会让请求等待，节点配置不符会拒绝。\n\n请确认现场有人、机器人周围安全、急停可及；重启完成前不要下发其他动作。`,
      `Restart the whole machine ${name}?\n\nThis writes the one-shot Node label rlark.io/restart-request: the robot's tuner stops the driver, powers off and reboots the machine once (only kubelet, without powering off, when the node profile is kubelet-restart-required). A Run that is using the robot is interrupted at once, not waited for, and the arms sink. An emergency stop, a fault or another maintenance in progress holds the request back, and a node profile that does not hold refuses it.\n\nMake sure someone is on site, the robot's surroundings are safe, and its emergency stop is reachable; send no other action until it finishes.`,
    );
    if (!(await confirmInPage(message, t("整机重启", "Restart"), zh))) return;
    restart.start({
      key: keyOf(item),
      node: name,
      namespace: item.metadata.namespace,
      nodeUID: item.spec.nodeUID,
    });
  };

  return {
    deletePending,
    admissionPending,
    actionError,
    setActionError,
    recheckKey,
    power,
    restart,
    rejoinNotice,
    rejoinTasks,
    submitRobotRejoin,
    removeRecord,
    actAdmission,
    powerPress,
    recheck,
    manualRobotRejoin,
    restartPress,
  };
}
