package node

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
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
		if isCategoryKey(key) {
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

func isManagementOwnedNodeLabel(key string) bool {
	return isCategoryKey(key) || isSiteOwnedNodeLabel(key)
}

// isCategoryKey: the node's category, or one of its category tags (rlark.io/node-category-<category>).
func isCategoryKey(key string) bool {
	return key == rlarkv1alpha1.LabelNodeCategory || strings.HasPrefix(key, rlarkv1alpha1.LabelNodeCategory+"-")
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
		if !named || domain == "" || domain == "kubernetes.io" || domain == "k8s.io" || strings.HasSuffix(domain, ".kubernetes.io") || strings.HasSuffix(domain, ".k8s.io") {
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
	for _, entry := range siteOwnedLabels {
		if key == entry || (strings.HasSuffix(entry, "/") || strings.HasSuffix(entry, "-")) && strings.HasPrefix(key, entry) {
			return true
		}
	}
	return false
}

// isSiteOwnedNodeAnnotation: what the management plane says of a robot beside its labels (who set its desired power),
// and the node's link record, which Station API writes from what the node's station-gateway reports.
func isSiteOwnedNodeAnnotation(key string) bool {
	// Every category tag an administrator sets (rlark.io/node-category-<category>), the ones added here too.
	return strings.HasPrefix(key, rlarkv1alpha1.LabelNodeCategory+"-") || strings.HasPrefix(key, nodeRobotLabelPrefix) || key == stationMarkSetAnnotation || key == rlarkv1alpha1.NodeLinkAnnotation
}

// nodeReport is one report of a node onto its management Node, written as a merge patch of only the fields the
// report owns: a full Update from an agent built against an older NodeSpec would drop the fields it does not know,
// such as the spec.displayName an administrator set.
type nodeReport struct {
	before client.Patch
	tenant string
}

func beginNodeReport(mgmtNode *rlarkv1alpha1.Node) nodeReport {
	return nodeReport{before: client.MergeFrom(mgmtNode.DeepCopy()), tenant: mgmtNode.Labels[tenant.IDLabel]}
}

// patch writes the report. The gateway writes the tenant onto every object it stores; the node has no such label,
// and the report must not take it off the management Node.
func (r nodeReport) patch(ctx context.Context, management client.Client, mgmtNode *rlarkv1alpha1.Node) error {
	if _, reported := mgmtNode.Labels[tenant.IDLabel]; !reported && r.tenant != "" {
		mgmtNode.Labels[tenant.IDLabel] = r.tenant
	}
	return management.Patch(ctx, mgmtNode, r.before)
}

// podFinished: a run-once Task's Pod that ended holds no node, so a drain does not stop its Task.
func podFinished(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}
