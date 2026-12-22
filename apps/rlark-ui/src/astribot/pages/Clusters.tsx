import { useMemo, useState, type ComponentProps } from "react";
import { Pencil } from "lucide-react";
import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import { hasAuthSession } from "../../api";
import {
  ClustersPage as UpstreamClustersPage,
  NodeDetailReal as UpstreamNodeDetailReal,
} from "../../pages/Clusters";
import { displayNameApi } from "../api";
import {
  displayNameError,
  displayNameMessage,
  displayNameRefusal,
} from "../lib/displayName";
import { NodeName } from "../components/NodeName";
import { NodeLinks } from "../components/NodeLinks";
import { RobotNodeControls } from "../components/RobotControls";
import { NodeCameras } from "../components/NodeCameras";
import { useNodeNetworks } from "../components/useNodeNetworks";
import { nodeNetworkKey } from "../lib/nodeNetwork";
import "./Clusters.css";
import "../components/nodeNetwork.css";

export { ClusterDetailReal } from "../../pages/Clusters";

export function ClustersPage({
  onTaskNavigate,
  ...props
}: Omit<ComponentProps<typeof UpstreamClustersPage>, "renderNodeDetail"> & {
  onTaskNavigate?: (name: string) => void;
}) {
  return (
    <UpstreamClustersPage
      {...props}
      renderNodeDetail={(node, onNodeUpdated) => (
        <NodeDetailReal
          node={node}
          copy={props.copy}
          onTaskNavigate={onTaskNavigate}
          onDisplayNameSaved={hasAuthSession("admin") ? onNodeUpdated : undefined}
        />
      )}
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
  const networks = useNodeNetworks(useMemo(() => [node], [node]));

  return (
    <UpstreamNodeDetailReal
      node={node}
      copy={c}
      onTaskNavigate={onTaskNavigate}
      showConditions={showConditions}
      title={<NodeDisplayNameEditor node={node} zh={zh} onSaved={onDisplayNameSaved} />}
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
