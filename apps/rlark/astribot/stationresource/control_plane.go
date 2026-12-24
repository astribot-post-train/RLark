package stationresource

// ControlPlaneNamespace holds what the control planes of new clusters handed over, a Secret each, apart from the member
// credentials Station API only reads.
const ControlPlaneNamespace = "station-control-planes"

// ControlPlaneSecretName is the Secret that holds what the machine that became the control plane of a cluster handed over.
func ControlPlaneSecretName(clusterID string) string { return "control-plane-" + clusterID }

// The keys of that Secret: the administrator's kubeconfig, the CA of the registry the machine's installer trusts, and
// the models of its GPUs, a line each.
const (
	ControlPlaneKubeconfig = "admin.conf"
	ControlPlaneRegistryCA = "registry-ca.crt"
	ControlPlaneGPUs       = "gpus"
)
