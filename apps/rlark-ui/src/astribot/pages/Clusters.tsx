import { useMemo, useState, type ReactNode } from "react";
import { Pencil } from "lucide-react";
import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import { hasAuthSession } from "../../api";
import {
  ClusterDetailReal as UpstreamClusterDetailReal,
  ClustersPage as UpstreamClustersPage,
  NodeDetailReal as UpstreamNodeDetailReal,
} from "../../pages/Clusters";
import { displayNameApi } from "../api";
import {
  displayNameError,
  displayNameMessage,
  displayNameRefusal,
  nodeLabel,
} from "../lib/displayName";
import { NodeName } from "../components/NodeName";
import { ClusterName } from "../components/ClusterName";
import { useClusters } from "../components/useClusters";
import { NodeResourceBrowser } from "../components/NodeResourceBrowser";
import { NodeLinks } from "../components/NodeLinks";
import { RobotNodeControls } from "../components/RobotControls";
import { NodeCameras } from "../components/NodeCameras";
import { useNodeNetworks } from "../components/useNodeNetworks";
import { nodeNetworkKey } from "../lib/nodeNetwork";
import "./Clusters.css";
import "../components/nodeNetwork.css";

export function ClustersPage({
  copy: c,
  initialView,
  selectedNodeName,
  onNavigate,
  onTaskNavigate,
}: {
  copy: Copy;
  initialView?: "clusters" | "nodes";
  selectedNodeName?: string;
  onNavigate?: (name?: string) => void;
  onTaskNavigate?: (name: string) => void;
}) {
  const clusters = useClusters();
  const renderClusterName = (namespace: string) => (
    <ClusterName clusters={clusters} namespace={namespace} />
  );

  return (
    <UpstreamClustersPage
      copy={c}
      initialView={initialView}
      selectedNodeName={selectedNodeName}
      onNavigate={onNavigate}
      onTaskNavigate={onTaskNavigate}
      renderClusterName={renderClusterName}
      renderClusterDetail={(namespace, nodes) => (
        <ClusterDetailReal
          name={renderClusterName(namespace)}
          nodes={nodes}
          copy={c}
        />
      )}
      renderNodeBrowser={(props) => (
        <NodeResourceBrowser {...props} clusters={clusters} copy={c} />
      )}
      renderNodeDetail={(node, onNodeUpdated) => (
        <NodeDetailReal
          node={node}
          copy={c}
          onTaskNavigate={onTaskNavigate}
          onDisplayNameSaved={hasAuthSession("admin") ? onNodeUpdated : undefined}
        />
      )}
    />
  );
}

export function ClusterDetailReal({
  name,
  nodes,
  copy,
}: {
  name: ReactNode;
  nodes: CRDNode[];
  copy: Copy;
}) {
  return (
    <UpstreamClusterDetailReal
      name={name}
      nodes={nodes}
      copy={copy}
      renderNodeName={(node) => <NodeName node={node} />}
      nodeSortKey={nodeLabel}
    />
  );
}

function NodeDisplayNameEditor({
  node,
  zh,
  onSaved,
}: {
  node: CRDNode;
  zh: boolean;
  onSaved?: (node: CRDNode) => void;
}) {
  const [draft, setDraft] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const save = async (value: string) => {
    const trimmed = value.trim();
    if (trimmed === (node.spec.displayName ?? "")) {
      setDraft(null);
      setError("");
      return;
    }
    const invalid = displayNameError(trimmed, "", []);
    if (invalid) {
      setError(displayNameMessage(invalid, "node", zh));
      return;
    }
    setSaving(true);
    try {
      onSaved!(
        await displayNameApi.node(
          node.metadata.name,
          node.metadata.namespace ?? "",
          trimmed,
        ),
      );
      setDraft(null);
      setError("");
    } catch (e) {
      const refusal = displayNameRefusal(e);
      setError(
        refusal
          ? displayNameMessage(refusal, "node", zh)
          : e instanceof Error
            ? e.message
            : String(e),
      );
    } finally {
      setSaving(false);
    }
  };

  if (draft === null) {
    const editLabel = zh ? "修改显示名" : "Edit display name";
    return (
      <h3 className="job-title-row">
        <NodeName node={node} />
        {onSaved && (
          <button
            type="button"
            className="job-title-edit-btn"
            onClick={() => {
              setDraft(node.spec.displayName ?? "");
              setError("");
            }}
            title={editLabel}
            aria-label={editLabel}
          >
            <Pencil size={16} />
          </button>
        )}
      </h3>
    );
  }

  return (
    <div className="node-name-edit">
      <div className="job-name-edit">
        <input
          value={draft}
          maxLength={64}
          autoFocus
          disabled={saving}
          placeholder={node.metadata.name}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") void save(draft);
            else if (e.key === "Escape") setDraft(null);
          }}
        />
        {saving && <span className="job-name-saving">...</span>}
      </div>
      <small className="muted">
        {zh
          ? `节点名 ${node.metadata.name}（Kubernetes 名，调度用，不变）；留空则显示节点名。回车保存，Esc 取消`
          : `Node name ${node.metadata.name} (the Kubernetes name, used for scheduling, never changes); leave empty to show it. Enter saves, Esc cancels`}
      </small>
      {error && <span className="job-name-edit-error">{error}</span>}
    </div>
  );
}

export function NodeDetailReal({
  node,
  copy: c,
  onTaskNavigate,
  onDisplayNameSaved,
  showConditions = false,
}: {
  node: CRDNode;
  copy: Copy;
  onTaskNavigate?: (name: string) => void;
  onDisplayNameSaved?: (node: CRDNode) => void;
  showConditions?: boolean;
}) {
  const zh = c.nav.overview === "总览";
  const clusters = useClusters();
  const networks = useNodeNetworks(useMemo(() => [node], [node]));

  return (
    <UpstreamNodeDetailReal
      node={node}
      copy={c}
      onTaskNavigate={onTaskNavigate}
      showConditions={showConditions}
      renderClusterName={(namespace) => (
        <ClusterName clusters={clusters} namespace={namespace} />
      )}
      renderNodeTitle={(n) => (
        <NodeDisplayNameEditor node={n} zh={zh} onSaved={onDisplayNameSaved} />
      )}
      nodeLabelText={nodeLabel(node)}
      afterHeader={
        <>
          <RobotNodeControls node={node} zh={zh} />
          <NodeCameras
            node={node.metadata.name}
            namespace={node.metadata.namespace ?? ""}
            labels={node.metadata.labels}
            published={node.metadata.annotations?.["rlark.io/cameras"]}
            zh={zh}
          />
        </>
      }
      beforeSideInfo={
        <NodeLinks network={networks[nodeNetworkKey(node)]} zh={zh} />
      }
    />
  );
}
