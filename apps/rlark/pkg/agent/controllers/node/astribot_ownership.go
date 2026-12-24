package node

import (
	"fmt"
	"slices"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// nodeRobotLabelPrefix: a robot's identity (rlark.io/robot-model, -body, -id) and what people ask of it (call-mute, pose).
const nodeRobotLabelPrefix = "rlark.io/robot-"

// stationMarkSetAnnotation is a Station's mark of a node with its reason, which the robot's power service serves
// to its device layer for its lamp.
const stationMarkSetAnnotation = "rlark.io/station-mark-set"

// managementNodeLabels are declared on the management Node besides the robot-* ones: a node's place in a rolling
// change of its machine and a request that the whole machine restart, its accelerator (the nvidia-gpu Addon selects
// by it), the robot Station it stands at and that Station's mark of it.
var managementNodeLabels = map[string]bool{
	"rlark.io/rollout-wave": true, "rlark.io/restart-request": true, "rlark.io/accelerator": true,
	"rlark.io/station": true, "rlark.io/station-mark": true,
}

// managementNodeAnnotations are declared on the management Node besides the category and robot-* ones: a Station's mark
// and the node's link record, which Station API writes from what the node's station-gateway reports.
var managementNodeAnnotations = map[string]bool{stationMarkSetAnnotation: true, rlarkv1alpha1.NodeLinkAnnotation: true}

func isManagementOwnedNodeLabel(key string) bool {
	return rlarkv1alpha1.IsNodeCategoryKey(key) || isSiteOwnedNodeLabel(key)
}

// siteOwnedLabels are the labels a site declares on the management Node
// besides RLark's own: SetManagementOwnedLabels.
var siteOwnedLabels []string

// SetManagementOwnedLabels names further labels whose value is the
// management Node's (--management-node-labels): a key, or all keys that begin
// with an entry ending in "/" or "-". A label a node gives itself must not be
// among them: the agent removes from the node what the management Node lacks.
func SetManagementOwnedLabels(entries []string) error {
	for _, entry := range entries {
		domain, _, named := strings.Cut(entry, "/")
		kubernetes := strings.HasSuffix("."+domain, ".kubernetes.io") || strings.HasSuffix("."+domain, ".k8s.io")
		if !named || domain == "" || kubernetes {
			return fmt.Errorf("management node label %q: a label of a domain other than Kubernetes' own, as domain/name or domain/ for all of them", entry)
		}
	}
	siteOwnedLabels = entries
	return nil
}

// isSiteOwnedNodeLabel: the labels declared on the management Node, like the node's category, and those the site names.
func isSiteOwnedNodeLabel(key string) bool {
	if strings.HasPrefix(key, nodeRobotLabelPrefix) || managementNodeLabels[key] {
		return true
	}
	return slices.ContainsFunc(siteOwnedLabels, func(entry string) bool {
		isPrefix := strings.HasSuffix(entry, "/") || strings.HasSuffix(entry, "-")
		return key == entry || isPrefix && strings.HasPrefix(key, entry)
	})
}

// isSiteOwnedNodeAnnotation: every category tag an administrator sets (rlark.io/node-category-<category>), what the
// management plane says of a robot beside its labels (who set its desired power), and managementNodeAnnotations.
func isSiteOwnedNodeAnnotation(key string) bool {
	return rlarkv1alpha1.IsNodeCategoryKey(key) || strings.HasPrefix(key, nodeRobotLabelPrefix) || managementNodeAnnotations[key]
}
