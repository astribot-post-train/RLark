import type { ReactNode } from "react";
import { AlertTriangle, Info } from "lucide-react";
import { StatusBadge } from "../../components/shared";
import type { Phase } from "../../data";
import { copy } from "../../i18n";
import type { CRDNode } from "../../types";
import { categoryLabels, getNodeCategories } from "../../utils/nodes";
import { NodeName } from "../components/NodeName";
import { phaseOf } from "../components/useNodeBrowserFilters";
import { bilingual } from "../i18n";
import { seenTime } from "../lib/machine";
import { nodeNetworkModel } from "../lib/nodeNetwork";
import { removalWorkloadPreview } from "../lib/nodeRemoval";
import type { RemovalTarget } from "./useRemovalPreflight";

export function NodePhaseBadge({ node, zh }: { node: CRDNode; zh: boolean }) {
  return (
    <StatusBadge phase={phaseOf(node) as Phase} copy={copy[zh ? "zh" : "en"]} />
  );
}

function NodeFactsSection({
  node,
  target,
  zh,
}: {
  node: CRDNode;
  target: RemovalTarget;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const nodeIP = nodeNetworkModel(node).addresses.find((address) => address.kind === "node")?.address;
  const nodeType = categoryLabels[getNodeCategories(node)[0] ?? "unknown"];
  const uidLabel = target.nodeUID
    ? t("UID 已核实", "UID verified")
    : t("按名称删除", "Removal by name");
  return (
    <section className="remove-node-section" aria-labelledby="remove-node-facts-title">
      <h3 id="remove-node-facts-title">{t("节点信息", "Node details")}</h3>
      <div className="remove-node-facts">
        <div>
          <small>{t("集群", "Cluster")}</small>
          <strong title={target.cluster.name}>{target.cluster.name}</strong>
        </div>
        <div>
          <small>{t("节点名", "Node name")}</small>
          <strong title={node.metadata.name}>
            <NodeName node={node} />
          </strong>
        </div>
        <div>
          <small>{t("节点 IP", "Node IP")}</small>
          <strong>{nodeIP ?? "—"}</strong>
        </div>
        <div>
          <small>{t("状态", "Status")}</small>
          <NodePhaseBadge node={node} zh={zh} />
        </div>
        <div className="remove-node-type-fact">
          <small>{t("类型", "Type")}</small>
          <span className="remove-node-type-chip">{t(nodeType.zh, nodeType.en)}</span>
        </div>
        <div className="remove-node-uid-fact">
          <span
            className={`remove-node-uid-badge${target.nodeUID ? " verified" : " unverified"}`}
          >
            <span aria-hidden="true">{target.nodeUID ? "✓" : "!"}</span>
            {uidLabel}
          </span>
        </div>
      </div>
    </section>
  );
}

function removalSteps(robot: boolean, podCount: number, zh: boolean) {
  const t = bilingual(zh);
  return [
    {
      title: t("预检并准备节点", "Check and prepare the node"),
      detail: robot
        ? t(
            "机器人先停驱动再下电；正被 Run 或会话占用时也照做，占用它的会话会被结束。",
            "The robot driver is stopped, then power is turned off. A Run or session using the robot does not block this: its session is ended.",
          )
        : t("检查节点状态和移除条件。", "Check the node state and removal prerequisites."),
    },
    {
      title: t(
        `停止节点上的 ${podCount} 个任务`,
        `Stop ${podCount} ${podCount === 1 ? "workload" : "workloads"} on this node`,
      ),
      detail: t(
        "任务会按现有调度逻辑在其他节点重新启动。",
        "Workloads restart on other nodes according to the existing scheduler.",
      ),
    },
    {
      title: t("移出隧道并重置机器", "Leave the tunnel and reset the machine"),
      detail: t("机器可达时执行 kubeadm reset。", "Run kubeadm reset when the machine is reachable."),
    },
    {
      title: t("删除 Node 并确认移除", "Delete the Node and verify removal"),
      detail: t(
        "移除在控制面持续执行，可在任务中心查看阶段。",
        "Removal continues on the control plane. Follow its stages in the task center.",
      ),
    },
  ];
}

function RemovalStepsSection({
  robot,
  podCount,
  zh,
}: {
  robot: boolean;
  podCount: number;
  zh: boolean;
}) {
  return (
    <section className="remove-node-section" aria-labelledby="remove-node-steps-title">
      <h3 id="remove-node-steps-title">{bilingual(zh)("将执行", "What will happen")}</h3>
      <ol className="remove-node-steps">
        {removalSteps(robot, podCount, zh).map((step, index) => (
          <li key={index}>
            <span>{index + 1}</span>
            <div>
              <strong>{step.title}</strong>
              <small>{step.detail}</small>
            </div>
          </li>
        ))}
      </ol>
    </section>
  );
}

function RemovalWorkloadsSection({ pods, zh }: { pods: string[]; zh: boolean }) {
  const t = bilingual(zh);
  const preview = removalWorkloadPreview(pods, 6);
  return (
    <section className="remove-node-section" aria-labelledby="remove-node-workloads-title">
      <h3 id="remove-node-workloads-title">
        {t(`将停止的任务 · ${pods.length}`, `Workloads to stop · ${pods.length}`)}
      </h3>
      {preview.visible.length ? (
        <div className="remove-node-workloads">
          {preview.visible.map((workload) => (
            <span className="tag-value-chip" title={workload} key={workload}>
              {workload}
            </span>
          ))}
          {preview.hiddenCount > 0 && (
            <span className="remove-node-workload-more">
              {t(`还有 ${preview.hiddenCount} 个`, `${preview.hiddenCount} more`)}
            </span>
          )}
        </div>
      ) : (
        <p className="remove-node-empty-workloads">
          {t("此节点上没有运行中的任务。", "No running workloads are assigned to this node.")}
        </p>
      )}
    </section>
  );
}

function RemovalNotice({
  tone,
  title,
  children,
}: {
  tone: "warning" | "info";
  title: string;
  children: ReactNode;
}) {
  const Icon = tone === "warning" ? AlertTriangle : Info;
  return (
    <div className={`remove-node-${tone}`} role="note">
      <Icon size={17} aria-hidden="true" />
      <div>
        <strong>{title}</strong>
        <span>{children}</span>
      </div>
    </div>
  );
}

function RemovalNotices({ node, target, zh }: { node: CRDNode; target: RemovalTarget; zh: boolean }) {
  const t = bilingual(zh);
  const inUse = node.metadata.annotations?.["rlark.io/in-use"];
  const unseenAt = target.unseen ? seenTime(target.unseen, Date.now()) : undefined;
  const unseenSince = unseenAt ? t(`自 ${unseenAt} 起`, `since ${unseenAt}`) : t("最近", "recently");
  return (
    <>
      {inUse && (
        <RemovalNotice tone="warning" title={t("节点正在使用中", "The node is in use")}>
          {t(
            `使用它的组件：${inUse}。删除不会等它们结束。`,
            `In use by: ${inUse}. Removal does not wait for them to finish.`,
          )}
        </RemovalNotice>
      )}
      {target.unseen !== undefined && (
        <RemovalNotice
          tone="warning"
          title={t("机器可能无法远程到达", "The machine may be unreachable remotely")}
        >
          {t(
            `场地 Hub ${unseenSince}未观测到这台机器的入口。删除后隧道也会拆除，可能只能到机器现场重新入网。`,
            `No site Hub has observed this machine's entry ${unseenSince}. Removal also tears down its tunnel, so it may need to be rejoined from the machine.`,
          )}
        </RemovalNotice>
      )}
      {!target.nodeUID && (
        <RemovalNotice
          tone="info"
          title={t(
            "未核实节点身份，将按名称删除",
            "Node identity is unverified. Removal will target this name.",
          )}
        >
          {t(
            "集群中存在同名 Node 时会移除该对象；否则清理 RLark 保留的同名入网、场站节点和管理面记录。",
            "A matching Node in the cluster will be removed. Otherwise, RLark will clear its retained join, site-node, and management records for this name.",
          )}
        </RemovalNotice>
      )}
    </>
  );
}

// What the removal is about to do, shown before it can be confirmed.
export function RemovalImpact({ node, target, zh }: { node: CRDNode; target: RemovalTarget; zh: boolean }) {
  const robot = getNodeCategories(node).includes("robot");
  return (
    <>
      <NodeFactsSection node={node} target={target} zh={zh} />
      <RemovalStepsSection robot={robot} podCount={target.pods.length} zh={zh} />
      <RemovalWorkloadsSection pods={target.pods} zh={zh} />
      <RemovalNotices node={node} target={target} zh={zh} />
    </>
  );
}
