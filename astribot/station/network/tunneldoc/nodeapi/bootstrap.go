package nodeapi

import "encoding/json"

// RedeemRequest spends the one-time code of a node's admission for the machine that holds the WireGuard key
// (POST /v1/bootstrap/redeem).
type RedeemRequest struct {
	Code      string `json:"code"`
	PublicKey string `json:"public_key"`
}

// The states of a RedeemAnswer.
const (
	// RedeemPending is a code that waits for what Reason says: the machine asks again.
	RedeemPending = "pending"
	// RedeemReady is a code whose machine has what it joins with.
	RedeemReady    = "ready"
	RedeemRejected = "rejected"
)

// RedeemAnswer is what Station API admits a machine with.
type RedeemAnswer struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	AdmittedNode
	// Config is the document of the machine's tunnel.
	Config json.RawMessage `json:"config,omitempty"`
	// ControlPlane makes the machine its new cluster's control plane instead of a worker.
	ControlPlane *NewControlPlane `json:"control_plane,omitempty"`
}

// AdmittedNode is the node a machine becomes.
type AdmittedNode struct {
	ClusterID     string `json:"cluster_id,omitempty"`
	NodeName      string `json:"node_name,omitempty"`
	TunnelAddress string `json:"tunnel_address,omitempty"`
	// Join is what the machine joins its cluster with; a new control plane has none.
	Join ClusterJoin `json:"join,omitzero"`
	// Labels are "key=value,...", Taints "key=value:effect,...".
	Labels string `json:"labels,omitempty"`
	Taints string `json:"taints,omitempty"`
}

// ClusterJoin is what kubeadm join takes.
type ClusterJoin struct {
	APIServer  string `json:"api_server"`
	Token      string `json:"token"`
	CACertHash string `json:"ca_cert_hash"`
}

// NewControlPlane is the cluster a machine makes.
type NewControlPlane struct {
	Name          string `json:"name"`
	PodSubnet     string `json:"pod_subnet"`
	ServiceSubnet string `json:"service_subnet"`
}

// ControlPlaneHandover gives RLark what it installs its part of a new cluster with, for the code that made the machine
// the cluster's control plane (POST /v1/bootstrap/control-plane).
type ControlPlaneHandover struct {
	Code      string `json:"code"`
	PublicKey string `json:"public_key"`
	// Kubeconfig is the administrator's, RegistryCA the CA of the registry the machine's installer trusts, GPUs the
	// models of the machine's GPUs, a line each.
	Kubeconfig string `json:"kubeconfig"`
	RegistryCA string `json:"registry_ca"`
	GPUs       string `json:"gpus"`
}
