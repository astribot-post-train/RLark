import { useMemo, type ReactNode } from "react";
import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import { hasAuthSession } from "../../api";
import {
  ClusterDetailReal as UpstreamClusterDetailReal,
  ClustersPage as UpstreamClustersPage,
  NodeDetailReal as UpstreamNodeDetailReal,
} from "../../pages/Clusters";
import { nodeLabel } from "../lib/displayName";
import { NodeDisplayNameEditor } from "../components/NodeDisplayNameEditor";
import { NodeName } from "../components/NodeName";
import { ClusterName } from "../components/ClusterName";
import { useClusters } from "../components/useClusters";
import { NodeResourceBrowser } from "../components/NodeResourceBrowser";
import { NodeLinks } from "../components/NodeLinks";
import { RobotNodeControls } from "../components/RobotControls";
import { NodeCameras } from "../components/NodeCameras";
import { useNodeNetworks } from "../components/useNodeNetworks";
import { nodeNetworkKey } from "../lib/nodeNetwork";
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
      renderNodeTitle={(n) =>
        onDisplayNameSaved ? (
          <NodeDisplayNameEditor node={n} zh={zh} onSaved={onDisplayNameSaved} />
        ) : (
          <h3 className="job-title-row">
            <NodeName node={n} />
          </h3>
        )
      }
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
