import { useMemo, type ComponentProps } from "react";
import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import { hasAuthSession } from "../../api";
import {
  ClustersPage as UpstreamClustersPage,
  NodeDetailReal as UpstreamNodeDetailReal,
} from "../../pages/Clusters";
import { NodeDisplayNameEditor } from "../components/NodeDisplayNameEditor";
import { NodeName } from "../components/NodeName";
import { NodeLinks } from "../components/NodeLinks";
import { RobotNodeControls } from "../components/RobotControls";
import { NodeCameras } from "../components/NodeCameras";
import { useNodeNetworks } from "../components/useNodeNetworks";
import { isZh } from "../i18n";
import { nodeNetworkKey } from "../lib/nodeNetwork";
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
  const zh = isZh(c);
  const networks = useNodeNetworks(useMemo(() => [node], [node]));

  return (
    <UpstreamNodeDetailReal
      node={node}
      copy={c}
      onTaskNavigate={onTaskNavigate}
      showConditions={showConditions}
      title={
        onDisplayNameSaved ? (
          <NodeDisplayNameEditor node={node} zh={zh} onSaved={onDisplayNameSaved} />
        ) : (
          <h3 className="job-title-row">
            <NodeName node={node} />
          </h3>
        )
      }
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
