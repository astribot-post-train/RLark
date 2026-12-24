import { useMemo } from "react";
import type { CRDNode } from "../../types";
import { hasAuthSession } from "../../api";
import { NodeDisplayNameEditor } from "./NodeDisplayNameEditor";
import { NodeName } from "./NodeName";
import { NodeLinks } from "./NodeLinks";
import { RobotNodeControls } from "./RobotControls";
import { NodeCameras } from "./NodeCameras";
import { useNodeNetworks } from "./useNodeNetworks";
import { keyOf } from "../lib/stationKeys";
import "./nodeNetwork.css";

// What our console adds to the official node page (pages/Clusters.tsx).

// The node's name; an administrator can change it where the page takes the saved node.
export function NodeDetailTitle({ node, zh, onSaved }: {
  node: CRDNode;
  zh: boolean;
  onSaved?: (node: CRDNode) => void;
}) {
  if (onSaved && hasAuthSession("admin"))
    return <NodeDisplayNameEditor node={node} zh={zh} onSaved={onSaved} />;
  return (
    <h3 className="job-title-row">
      <NodeName node={node} />
    </h3>
  );
}

export function RobotDetail({ node, zh }: { node: CRDNode; zh: boolean }) {
  return (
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
  );
}

export function NodeDetailLinks({ node, zh }: { node: CRDNode; zh: boolean }) {
  const networks = useNodeNetworks(useMemo(() => [node], [node]));
  return <NodeLinks network={networks[keyOf(node)]} zh={zh} />;
}
