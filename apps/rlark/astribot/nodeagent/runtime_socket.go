package nodeagent

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

const (
	// HostRun is where a node Agent sees the host's /run. Every runtime socket kubeadm records on a Node
	// lies under /run (containerd, containerd-fleet, containerd-robot, k3s), so one DaemonSet serves all.
	HostRun = "/host/run"
	// CRISocketAnnotation is the runtime socket kubeadm records on each Node it joins.
	CRISocketAnnotation = "kubeadm.alpha.kubernetes.io/cri-socket"
)

// HostRunSocket is the node Agent's path to the runtime socket a Node records in CRISocketAnnotation.
func HostRunSocket(node *corev1.Node) (string, error) {
	recorded := node.Annotations[CRISocketAnnotation]
	if recorded == "" {
		return "", fmt.Errorf("node %s has no %s annotation; pass --containerd-socket", node.Name, CRISocketAnnotation)
	}
	path := strings.TrimPrefix(recorded, "unix://")
	for _, prefix := range []string{"/run/", "/var/run/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			return HostRun + "/" + rest, nil
		}
	}
	return "", fmt.Errorf("node %s runtime socket %q is not under /run; pass --containerd-socket", node.Name, recorded)
}
