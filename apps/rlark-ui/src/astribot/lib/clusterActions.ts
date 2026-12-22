import { bilingual } from "../i18n.js";

export type ClusterAction =
  | "cordon"
  | "uncordon"
  | "drain"
  | "undrain"
  | "delist"
  | "restore"
  | "delete";

type ActionSpec = {
  label: readonly [string, string];
  title: readonly [string, string];
  description: readonly [string, string];
  danger?: boolean;
};

export const clusterActions: Record<ClusterAction, ActionSpec> = {
  restore: {
    label: ["上架", "Restore"],
    title: ["上架：集群对用户恢复可见状态", "Restore: make the cluster visible to users"],
    description: ["恢复集群和节点对用户可见", "Make this cluster and its nodes visible to users again"],
  },
  cordon: {
    label: ["故障维修", "Cordon"],
    title: ["故障维修：暂停新任务调度到集群", "Cordon: stop scheduling new tasks to the cluster"],
    description: ["暂停新任务调度到集群", "Stop scheduling new tasks to this cluster"],
  },
  uncordon: {
    label: ["故障恢复", "Uncordon"],
    title: ["故障恢复：恢复集群的新任务调度", "Uncordon: resume scheduling new tasks to the cluster"],
    description: ["恢复集群的新任务调度", "Resume scheduling new tasks to this cluster"],
  },
  drain: {
    label: ["驱逐任务", "Drain"],
    title: ["驱逐任务：停止集群内所有运行中的 RLark 任务", "Drain: stop all running RLark tasks in the cluster"],
    description: ["停止集群内所有运行中的 RLark 任务", "Stop all running RLark tasks in this cluster"],
  },
  undrain: {
    label: ["取消驱逐", "Cancel drain"],
    title: ["取消驱逐任务并恢复排空前的调度状态", "Cancel draining and restore the pre-drain scheduling state"],
    description: ["取消排空并恢复排空前的调度状态", "Cancel draining and restore the pre-drain scheduling state"],
  },
  delist: {
    label: ["下架", "Delist"],
    title: ["下架：集群不再对用户可见", "Delist: stop showing the cluster to users"],
    description: ["下架后用户将无法看到该集群和节点", "Delist: stop showing this cluster and its nodes to users"],
  },
  delete: {
    label: ["删除", "Delete"],
    title: ["删除：永久清理集群及其数据面资源", "Delete: permanently remove the cluster and its data-plane resources"],
    description: ["删除将清理集群及其数据面资源，且无法恢复。", "Delete will remove the cluster and its data-plane resources permanently."],
    danger: true,
  },
};

export function clusterMenuActions(cluster: { phase: string; runningJobs: number }, pending: boolean, zh: boolean) {
  const t = bilingual(zh);
  const entry = (action: ClusterAction, disabled: boolean, titleOverride?: string) => ({
    action,
    label: t(...clusterActions[action].label),
    title: titleOverride ?? t(...clusterActions[action].title),
    danger: clusterActions[action].danger,
    disabled,
  });
  if (cluster.phase === "Delisted") return [entry("restore", pending), entry("delete", pending)];
  const drainDisabled = pending || cluster.phase !== "Cordoned";
  const noRunningJobs = cluster.runningJobs === 0;
  const delistOrDeleteDisabled = drainDisabled || !noRunningJobs;
  return [
    entry(cluster.phase === "Cordoned" ? "uncordon" : "cordon", pending),
    cluster.phase === "Draining"
      ? entry("undrain", pending)
      : entry(
          "drain",
          drainDisabled || noRunningJobs,
          cluster.phase === "Cordoned" && noRunningJobs
            ? t("无运行中任务", "No running jobs")
            : undefined,
        ),
    entry("delist", delistOrDeleteDisabled),
    entry("delete", delistOrDeleteDisabled),
  ];
}
