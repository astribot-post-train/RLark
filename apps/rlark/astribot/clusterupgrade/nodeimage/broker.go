// Package nodeimage lets a managed upgrade change the node Agent image of its own Cluster: the management-side broker
// and the client with which the member executor calls it.
package nodeimage

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// grantAnnotation is reserved for the management plane. It stores a
// grant and its direction on the same object as the image it authorizes, so
// the image and the spent grant share a single resourceVersion.
const grantAnnotation = "rlark.io/node-image-upgrade-grant"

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

func (g imageGrant) baseline() clusterupgrade.NodeAgentTarget {
	return clusterupgrade.NodeAgentTarget{ClusterUID: string(g.ClusterUID), Before: g.Before}
}

type grantPhase string

const (
	grantApproved   grantPhase = "Approved"
	grantApplied    grantPhase = "Applied"
	grantRolledBack grantPhase = "RolledBack"
)

type imageAction string

const (
	readImage      imageAction = "read"
	applyImage     imageAction = "apply"
	restoreImage   imageAction = "rollback"
	observeRollout imageAction = "observe"
)

var errNoGrant = errors.New("no matching active node Agent image grant")

// broker is the management-side authority for node Agent image changes.
// Its members are the operator's inventory: their verifier clients are never
// returned to, or constructed from credentials provided by, the Job.
type broker struct {
	management client.Client
	members    map[string]brokerMember
	// authorizer tells what a member may write before the broker issues its grant.
	authorizer kubernetes.Interface
}

type imageResult struct {
	Baseline clusterupgrade.NodeAgentTarget `json:"baseline"`
	Phase    grantPhase                     `json:"phase"`
	Ready    bool                           `json:"ready"`
}

// Execute re-reads and authorizes every operation. The worker supplies identity
// and direction. The images it names are only compared with the approved ones.
// A grant write that loses the Cluster resourceVersion race re-reads and re-authorizes.
func (b broker) Execute(ctx context.Context, request imageRequest, token string) (imageResult, error) {
	var result imageResult
	err := retry.RetryOnConflict(retry.DefaultRetry, func() (err error) {
		result, err = b.execute(ctx, request, token)
		return err
	})
	return result, err
}

func (b broker) execute(ctx context.Context, request imageRequest, token string) (imageResult, error) {
	cluster := &rlark.Cluster{}
	if err := b.management.Get(ctx, client.ObjectKey{Name: request.Cluster}, cluster); err != nil {
		return imageResult{}, err
	}
	member, err := b.member(cluster)
	if err != nil {
		return imageResult{}, err
	}
	grant, err := authorize(ctx, cluster, member, request.Executor, token)
	// Any action but observing also re-issues a grant that an operator removed.
	issue := errors.Is(err, errNoGrant) && request.Action != observeRollout &&
		mayIssueGrant(cluster, types.UID(request.Executor.ChildUID))
	if issue {
		grant, err = b.approve(ctx, cluster, member, request.Executor, token)
	}
	if err != nil {
		return imageResult{}, err
	}
	if !request.agreesWith(grant) {
		return imageResult{}, errNoGrant
	}
	daemonSet, err := member.client.AppsV1().DaemonSets(clusterupgrade.Namespace).Get(ctx, nodeagent.Name, metav1.GetOptions{})
	if err != nil {
		return imageResult{}, err
	}
	if daemonSet.UID != grant.DaemonSetUID || !managedNodeDaemonSet(daemonSet) {
		return imageResult{}, nodeagent.ErrImageDeclarationChanged
	}
	result := imageResult{Baseline: grant.baseline(), Phase: grant.Phase}
	switch request.Action {
	case readImage:
		if issue {
			err = b.storeGrant(ctx, cluster, grant)
		}
		return result, err
	case observeRollout:
		if grant.Phase == grantApproved {
			return result, nil
		}
		result.Ready, err = observeAvailableNodeAgents(ctx, member.client, daemonSet, declaredImage(grant))
		return result, err
	case applyImage, restoreImage:
		return result, b.change(ctx, cluster, grant, request.Action)
	default:
		return imageResult{}, errNoGrant
	}
}

// authorize returns the verified executor's active grant.
func authorize(ctx context.Context, cluster *rlark.Cluster, member brokerMember,
	identity clusterupgrade.ExecutorIdentity, token string) (imageGrant, error) {
	grant, err := readGrant(cluster, types.UID(identity.ChildUID))
	if err != nil {
		return imageGrant{}, err
	}
	if !time.Now().Before(grant.Expires) {
		return imageGrant{}, errNoGrant
	}
	return grant, clusterupgrade.VerifyExecutor(ctx, member.client, token, grant.ExecutorImage, identity)
}

// member refuses a Cluster that was replaced under the name in the inventory.
func (b broker) member(cluster *rlark.Cluster) (brokerMember, error) {
	member, found := b.members[cluster.Name]
	if !found || member.ClusterUID != cluster.UID {
		return brokerMember{}, errNoGrant
	}
	return member, nil
}

func readGrant(cluster *rlark.Cluster, childUID types.UID) (imageGrant, error) {
	var grant imageGrant
	imageOnly := cluster.DeletionTimestamp == nil &&
		cluster.Annotations[clusterupgrade.DriverAnnotation] == clusterupgrade.DriverImageOnly
	parsed := json.Unmarshal([]byte(cluster.Annotations[grantAnnotation]), &grant) == nil
	forChild := grant.ClusterUID == cluster.UID && grant.ChildUID == childUID
	if !imageOnly || !parsed || !forChild {
		return imageGrant{}, errNoGrant
	}
	if nodes := cluster.Spec.NodeAgents; nodes == nil || !nodes.Enabled || nodes.Image != declaredImage(grant) {
		return imageGrant{}, nodeagent.ErrImageDeclarationChanged
	}
	return grant, nil
}

// declaredImage is the node Agent image that a grant in this phase declares.
func declaredImage(grant imageGrant) string {
	switch grant.Phase {
	case grantApproved, grantRolledBack:
		return grant.Before
	case grantApplied:
		return grant.Target
	}
	return ""
}

// change spends the grant in the action's direction. A rolled back grant cannot
// be applied again.
func (b broker) change(ctx context.Context, cluster *rlark.Cluster, grant imageGrant, action imageAction) error {
	next := grantApplied
	if action == restoreImage {
		next = grantRolledBack
	}
	if grant.Phase == next {
		return nil
	}
	if grant.Phase == grantRolledBack {
		return errNoGrant
	}
	grant.Phase = next
	return b.storeGrant(ctx, cluster, grant)
}

// storeGrant writes the grant together with the image that it declares.
func (b broker) storeGrant(ctx context.Context, cluster *rlark.Cluster, grant imageGrant) error {
	payload, _ := json.Marshal(grant)
	updated := cluster.DeepCopy()
	updated.Spec.NodeAgents.Image = declaredImage(grant)
	updated.Annotations[grantAnnotation] = string(payload)
	// A late apply cannot race a rollback. Their grant and image updates use
	// the same Cluster resourceVersion, even if the rollback is a no-op.
	return b.management.Update(ctx, updated)
}

func managedNodeDaemonSet(ds *appsv1.DaemonSet) bool {
	return ds.DeletionTimestamp == nil && ds.Labels[nodeagent.ManagedByLabel] == nodeagent.ManagedBy
}

// VerifyCompletion checks the persisted management and member evidence of a
// completed checkpoint after the executor is gone. Grant expiry disables writes,
// but does not invalidate evidence for the same applied attempt.
func VerifyCompletion(cluster *rlark.Cluster, ds *appsv1.DaemonSet, job *rlark.ClusterUpgradeJob,
	checkpoint clusterupgrade.Checkpoint) bool {
	plan, err := clusterupgrade.ParseImagePlan(job.Spec.ConfigPatch, clusterupgrade.ManagedNodeMode)
	if err != nil || plan != checkpoint.ImagePlan {
		return false
	}
	grant, err := readGrant(cluster, job.UID)
	if err != nil {
		return false
	}
	sameAttempt := plan == grant.plan() && checkpoint.NodeAgent == grant.baseline()
	applied := grant.Phase == grantApplied && grant.ExecutorImage == job.Spec.Image
	rolledOut := ds.UID == grant.DaemonSetUID && managedNodeDaemonSet(ds) && fullyAvailable(ds, grant.Target)
	return sameAttempt && applied && rolledOut
}
