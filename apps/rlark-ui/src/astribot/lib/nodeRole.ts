// kubeadm marks a control-plane node by this label, whose value is empty.
export function isControlPlaneLabels(labels: Record<string, string> | undefined): boolean {
  return labels?.["node-role.kubernetes.io/control-plane"] !== undefined;
}
