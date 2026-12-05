package node

import rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"

// heldByVendor says whether a Node is of a robot its vendor holds: no agent
// runs on it, and station-controller beats for it while its tunnel answers.
func heldByVendor(node *rlarkv1alpha1.Node) bool {
	return node.Labels["rlark.io/robot-holder"] == "vendor" && node.Status.KubernetesNodeUID == ""
}
