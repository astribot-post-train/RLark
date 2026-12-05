package cluster

import (
	"slices"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// notHeld leaves out the robots their vendors hold: a cluster is not degraded
// for nodes that are not its to run anything on.
func notHeld(nodes []rlarkv1alpha1.Node) []rlarkv1alpha1.Node {
	return slices.DeleteFunc(slices.Clone(nodes), func(node rlarkv1alpha1.Node) bool {
		return node.Labels["rlark.io/robot-holder"] == "vendor" && node.Status.KubernetesNodeUID == ""
	})
}
