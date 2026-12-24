package node

import (
	corev1 "k8s.io/api/core/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// downwardNodeAnnotations are the management Node's annotations the node itself acts on: the manual locate call,
// the restart its claim holder asked for (run by the robot's power service) and its Station's mark. All are the
// management plane's (isSiteOwnedNodeAnnotation), so none goes back up.
var downwardNodeAnnotations = []string{"rlark.io/robot-call", "rlark.io/robot-restart", stationMarkSetAnnotation}

// pullManagementLabels puts the labels that are the management plane's on the local Node, takes off those the
// management Node does not declare, and answers whether it changed anything. A category is an annotation of the
// management Node; every other label reaches the local Node through the Gateway's relay.
func pullManagementLabels(mgmtNode *rlarkv1alpha1.Node, localNode *corev1.Node) bool {
	declared := make(map[string]string)
	for key, value := range mgmtNode.Labels {
		if isManagementOwnedNodeLabel(key) {
			declared[key] = value
		}
	}
	for key, value := range mgmtNode.Annotations {
		if rlarkv1alpha1.IsNodeCategoryKey(key) {
			declared[key] = value
		}
	}
	changed := false
	for key := range localNode.Labels {
		if _, keep := declared[key]; isManagementOwnedNodeLabel(key) && !keep {
			delete(localNode.Labels, key)
			changed = true
		}
	}
	for key, value := range declared {
		if current, found := localNode.Labels[key]; !found || current != value {
			localNode.Labels[key] = value
			changed = true
		}
	}
	return changed
}

// pullManagementAnnotations puts downwardNodeAnnotations of the management Node on the local Node, and answers
// whether it changed it.
func pullManagementAnnotations(mgmtNode *rlarkv1alpha1.Node, localNode *corev1.Node) bool {
	changed := false
	for _, key := range downwardNodeAnnotations {
		value, declared := mgmtNode.Annotations[key]
		if current, present := localNode.Annotations[key]; present == declared && current == value {
			continue
		}
		if !declared {
			delete(localNode.Annotations, key)
		} else {
			if localNode.Annotations == nil {
				localNode.Annotations = map[string]string{}
			}
			localNode.Annotations[key] = value
		}
		changed = true
	}
	return changed
}

// podFinished: a run-once Task's Pod that ended holds no node, so a drain does not stop its Task.
func podFinished(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}
