import { nodeLabel } from "../lib/displayName.js";

// A Node as the console shows it: its display name, and a robot's full body serial (rlark.io/body-serial) beside it in
// muted monospace; its Kubernetes name is on hover and on the node's page.
export type NodeRef = {
  metadata: { name: string; annotations?: Record<string, string> };
  spec?: { displayName?: string };
};

export function NodeName({ node }: { node: NodeRef }) {
  const label = nodeLabel(node);
  const serial = node.metadata.annotations?.["rlark.io/body-serial"];
  return (
    <span
      className="node-name"
      title={label !== node.metadata.name ? node.metadata.name : undefined}
    >
      {label}
      {serial && <span className="real-name"> · {serial}</span>}
    </span>
  );
}

// A display name, followed by the real name (cluster ID, Kubernetes name) in
// muted monospace when the two differ.
export function RealName({ label, name }: { label: string; name?: string }) {
  return (
    <>
      {label}
      {label !== name && <span className="real-name"> · {name}</span>}
    </>
  );
}
