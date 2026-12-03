import { nodeLabel } from "../lib/displayName.js";

// A Node as the console shows it: its display name alone, the name it was given in
// place of its host's; its Kubernetes name is on hover and on the node's page.
export type NodeRef = { metadata: { name: string }; spec?: { displayName?: string } };

export function NodeName({ node }: { node: NodeRef }) {
  const label = nodeLabel(node);
  return (
    <span className="node-name" title={label !== node.metadata.name ? node.metadata.name : undefined}>
      {label}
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
