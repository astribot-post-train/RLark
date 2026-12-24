package nodeimage

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/types"
)

// grantAnnotation is reserved for the management plane. It stores a
// grant and its direction on the same object as the image it authorizes, so
// the image and the spent grant share a single resourceVersion.
const grantAnnotation = "rlark.io/node-image-upgrade-grant"

// NodeAgentTarget is the baseline of a managed attempt, empty for a member
// without managed node Agents.
type NodeAgentTarget struct {
	ClusterUID string
	Before     string
}

type imageGrant struct {
	ClusterUID, DaemonSetUID, ChildUID types.UID
	Before, Target, ExecutorImage      string
	Deployment                         clusterupgrade.Images
	Expires                            time.Time
	Phase                              grantPhase
}

func (g imageGrant) plan() clusterupgrade.ImagePlan {
	return clusterupgrade.ImagePlan{Target: g.Deployment, NodeImage: g.Target}
}

func (g imageGrant) baseline() NodeAgentTarget {
	return NodeAgentTarget{ClusterUID: string(g.ClusterUID), Before: g.Before}
}

type grantPhase string

const (
	grantApproved   grantPhase = "Approved"
	grantApplied    grantPhase = "Applied"
	grantRolledBack grantPhase = "RolledBack"
)

var (
	errNoGrant = errors.New("no matching active node Agent image grant")
	// errGrantMissing is the refusal of an attempt that may still be issued one.
	errGrantMissing = fmt.Errorf("%w: none for this attempt", errNoGrant)
)

func readGrant(cluster *rlark.Cluster, childUID types.UID) (imageGrant, error) {
	stored := cluster.Annotations[grantAnnotation]
	var grant imageGrant
	readable := json.Unmarshal([]byte(stored), &grant) == nil
	if stored == "" || (readable && grant.ChildUID != childUID) {
		return imageGrant{}, errGrantMissing
	}
	imageOnly := cluster.DeletionTimestamp == nil &&
		cluster.Annotations[clusterupgrade.DriverAnnotation] == clusterupgrade.DriverImageOnly
	// A damaged grant proves nothing about its attempt and blocks until an operator removes it.
	if !readable || !imageOnly || grant.ClusterUID != cluster.UID {
		return imageGrant{}, errNoGrant
	}
	if nodes := cluster.Spec.NodeAgents; nodes == nil || !nodes.Enabled || nodes.Image != declaredImage(grant) {
		return imageGrant{}, nodeagent.ErrImageDeclarationChanged
	}
	return grant, nil
}

// declaredImage is the node Agent image that a grant in this phase declares.
func declaredImage(grant imageGrant) string {
	if grant.Phase == grantApplied {
		return grant.Target
	}
	return grant.Before
}

func managedNodeDaemonSet(ds *appsv1.DaemonSet) bool {
	return ds.DeletionTimestamp == nil && ds.Labels[nodeagent.ManagedByLabel] == nodeagent.ManagedBy
}

// VerifyCompletion checks the persisted management and member evidence of a
// completed attempt after the executor is gone. Grant expiry disables writes,
// but does not invalidate evidence for the same applied attempt.
func VerifyCompletion(cluster *rlark.Cluster, ds *appsv1.DaemonSet, job *rlark.ClusterUpgradeJob,
	completed clusterupgrade.ImagePlan, baseline NodeAgentTarget) bool {
	plan, err := clusterupgrade.ParseImagePlan(job.Spec.ConfigPatch, clusterupgrade.ManagedNodeMode)
	if err != nil || plan != completed {
		return false
	}
	grant, err := readGrant(cluster, job.UID)
	if err != nil {
		return false
	}
	sameAttempt := plan == grant.plan() && baseline == grant.baseline()
	applied := grant.Phase == grantApplied && grant.ExecutorImage == job.Spec.Image
	rolledOut := ds.UID == grant.DaemonSetUID && managedNodeDaemonSet(ds) && fullyAvailable(ds, grant.Target)
	return sameAttempt && applied && rolledOut
}
