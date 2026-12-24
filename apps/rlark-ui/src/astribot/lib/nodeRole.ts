const CONTROL_PLANE_ROLE_LABELS = [
  "node-role.kubernetes.io/control-plane",
  "node-role.kubernetes.io/master",
];

export function isControlPlaneLabels(labels: Record<string, string> | undefined): boolean {
  if (!labels) return false;
  const kubernetesRole = labels["kubernetes.io/role"];
  return (
    CONTROL_PLANE_ROLE_LABELS.some((label) => label in labels) ||
    kubernetesRole === "master" ||
    kubernetesRole === "control-plane"
  );
}
