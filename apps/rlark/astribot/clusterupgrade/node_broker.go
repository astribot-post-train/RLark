package clusterupgrade

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// NodeImageGrantAnnotation is reserved for the management plane. It stores a
// grant and its direction on the same object as the image it authorizes, so
// the image and the spent grant share a single resourceVersion.
const NodeImageGrantAnnotation = "rlark.io/node-image-upgrade-grant"

type NodeImageGrant struct {
	ClusterUID, DaemonSetUID, ChildUID types.UID
	Before, Target, ExecutorImage      string
	Deployment                         Images
	Expires                            time.Time
	Phase                              NodeImagePhase
}

type NodeImagePhase string

const (
	NodeImageApproved   NodeImagePhase = "Approved"
	NodeImageApplied    NodeImagePhase = "Applied"
	NodeImageRolledBack NodeImagePhase = "RolledBack"
)

type NodeImageAction string

const (
	ReadNodeImage      NodeImageAction = "read"
	ApplyNodeImage     NodeImageAction = "apply"
	RestoreNodeImage   NodeImageAction = "rollback"
	ObserveNodeRollout NodeImageAction = "observe"
)

var ErrNodeImageGrant = errors.New("no matching active node Agent image grant")

// NodeImageBroker is the management-side authority for node Agent image changes.
// Its members are the operator's inventory: their verifier clients are never
// returned to, or constructed from credentials provided by, the Job.
type NodeImageBroker struct {
	management client.Client
	members    map[string]brokerMember
	// issuer is set only where the operator lets a read issue batch grants.
	issuer *batchGrantIssuer
}

type NodeImageResult struct {
	ClusterUID types.UID      `json:"clusterUID"`
	Before     string         `json:"before"`
	Target     string         `json:"target"`
	Phase      NodeImagePhase `json:"phase"`
	Deployment Images         `json:"deployment"`
	Ready      bool           `json:"ready"`
}

// Execute re-reads and authorizes every operation. The worker supplies identity
// and direction only. The approved images never come from a worker request.
// A grant write that loses the Cluster resourceVersion race re-reads and re-authorizes.
func (b NodeImageBroker) Execute(ctx context.Context, cluster string, identity ExecutorIdentity, token string, action NodeImageAction) (NodeImageResult, error) {
	var result NodeImageResult
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var err error
		result, err = b.execute(ctx, cluster, identity, token, action)
		return err
	})
	return result, err
}

func (b NodeImageBroker) execute(ctx context.Context, name string, identity ExecutorIdentity, token string, action NodeImageAction) (NodeImageResult, error) {
	cluster := &rlark.Cluster{}
	if err := b.management.Get(ctx, client.ObjectKey{Name: name}, cluster); err != nil {
		return NodeImageResult{}, err
	}
	grant, member, err := b.authorize(ctx, cluster, identity, token)
	mayIssue := action == ReadNodeImage && b.issuer != nil && mayIssueGrant(cluster, identity)
	if mayIssue && errors.Is(err, ErrNodeImageGrant) {
		grant, member, err = b.issueGrant(ctx, cluster, identity, token)
	}
	if err != nil {
		return NodeImageResult{}, err
	}
	daemonSet, err := member.AppsV1().DaemonSets(Namespace).Get(ctx, nodeagent.Name, metav1.GetOptions{})
	if err != nil {
		return NodeImageResult{}, err
	}
	if daemonSet.UID != grant.DaemonSetUID || !managedNodeDaemonSet(daemonSet) {
		return NodeImageResult{}, nodeagent.ErrImageDeclarationChanged
	}
	result := NodeImageResult{ClusterUID: grant.ClusterUID, Before: grant.Before, Target: grant.Target, Phase: grant.Phase, Deployment: grant.Deployment}
	switch action {
	case ReadNodeImage:
		return result, nil
	case ObserveNodeRollout:
		if grant.Phase == NodeImageApproved {
			return result, nil
		}
		result.Ready, err = observeAvailableNodeAgents(ctx, member, daemonSet, declaredImage(grant))
		return result, err
	case ApplyNodeImage, RestoreNodeImage:
		return result, b.change(ctx, cluster, grant, action)
	default:
		return NodeImageResult{}, ErrNodeImageGrant
	}
}

// authorize returns the verified executor's active grant and its member's client.
func (b NodeImageBroker) authorize(ctx context.Context, cluster *rlark.Cluster, identity ExecutorIdentity, token string) (NodeImageGrant, kubernetes.Interface, error) {
	grant, err := readNodeImageGrant(cluster, types.UID(identity.ChildUID))
	if err != nil {
		return NodeImageGrant{}, nil, err
	}
	if !time.Now().Before(grant.Expires) {
		return NodeImageGrant{}, nil, ErrNodeImageGrant
	}
	member, err := b.member(cluster)
	if err != nil {
		return NodeImageGrant{}, nil, err
	}
	return grant, member.client, VerifyExecutor(ctx, member.client, token, grant.ExecutorImage, identity)
}

// issueGrant approves the verified executor's batch child and stores its grant.
func (b NodeImageBroker) issueGrant(ctx context.Context, cluster *rlark.Cluster, identity ExecutorIdentity, token string) (NodeImageGrant, kubernetes.Interface, error) {
	member, err := b.member(cluster)
	if err != nil {
		return NodeImageGrant{}, nil, err
	}
	grant, err := b.issuer.approve(ctx, cluster, member, identity, token)
	if err != nil {
		return NodeImageGrant{}, nil, err
	}
	return grant, member.client, b.storeGrant(ctx, cluster, grant)
}

// member refuses a Cluster that was replaced under the name in the inventory.
func (b NodeImageBroker) member(cluster *rlark.Cluster) (brokerMember, error) {
	member, found := b.members[cluster.Name]
	if !found || member.ClusterUID != cluster.UID {
		return brokerMember{}, ErrNodeImageGrant
	}
	return member, nil
}

func readNodeImageGrant(cluster *rlark.Cluster, childUID types.UID) (NodeImageGrant, error) {
	var grant NodeImageGrant
	imageOnly := cluster.DeletionTimestamp == nil && cluster.Annotations[DriverAnnotation] == DriverImageOnly
	parsed := json.Unmarshal([]byte(cluster.Annotations[NodeImageGrantAnnotation]), &grant) == nil
	forChild := grant.ClusterUID == cluster.UID && childUID != "" && grant.ChildUID == childUID
	if !imageOnly || !parsed || !forChild {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	if nodes := cluster.Spec.NodeAgents; nodes == nil || !nodes.Enabled || nodes.Image != declaredImage(grant) {
		return NodeImageGrant{}, nodeagent.ErrImageDeclarationChanged
	}
	return grant, nil
}

// declaredImage is the node Agent image that a grant in this phase declares.
func declaredImage(grant NodeImageGrant) string {
	switch grant.Phase {
	case NodeImageApproved, NodeImageRolledBack:
		return grant.Before
	case NodeImageApplied:
		return grant.Target
	}
	return ""
}

// change spends the grant in the action's direction. A rolled back grant cannot
// be applied again.
func (b NodeImageBroker) change(ctx context.Context, cluster *rlark.Cluster, grant NodeImageGrant, action NodeImageAction) error {
	next := NodeImageApplied
	if action == RestoreNodeImage {
		next = NodeImageRolledBack
	}
	if grant.Phase == next {
		return nil
	}
	if grant.Phase == NodeImageRolledBack {
		return ErrNodeImageGrant
	}
	grant.Phase = next
	return b.storeGrant(ctx, cluster, grant)
}

// storeGrant writes the grant together with the image that it declares.
func (b NodeImageBroker) storeGrant(ctx context.Context, cluster *rlark.Cluster, grant NodeImageGrant) error {
	payload, _ := json.Marshal(grant)
	updated := cluster.DeepCopy()
	updated.Spec.NodeAgents.Image = declaredImage(grant)
	updated.Annotations[NodeImageGrantAnnotation] = string(payload)
	// A late apply cannot race a rollback. Their grant and image updates use
	// the same Cluster resourceVersion, even if the rollback is a no-op.
	return b.management.Update(ctx, updated)
}

func managedNodeDaemonSet(ds *appsv1.DaemonSet) bool {
	return ds.DeletionTimestamp == nil && ds.Labels[nodeagent.ManagedByLabel] == nodeagent.ManagedBy
}

// VerifyManagedNodeCompletion checks persisted management and member evidence
// after the executor is gone. Grant expiry disables writes, but does not
// invalidate evidence for the same applied attempt.
func VerifyManagedNodeCompletion(cluster *rlark.Cluster, ds *appsv1.DaemonSet, job *rlark.ClusterUpgradeJob, checkpoint Checkpoint) bool {
	plan, err := ParseImagePlan(job.Spec.ConfigPatch, ManagedNodeMode)
	completed := checkpoint.Completed && !checkpoint.RollingBack
	if err != nil || !completed || plan != checkpoint.ImagePlan {
		return false
	}
	grant, err := readNodeImageGrant(cluster, job.UID)
	if err != nil {
		return false
	}
	sameNodeAgent := grant.ClusterUID == types.UID(checkpoint.NodeAgent.ClusterUID) && grant.Before == checkpoint.NodeAgent.Before && grant.Target == plan.NodeImage
	sameAttempt := grant.Phase == NodeImageApplied && grant.Deployment == plan.Target && grant.ExecutorImage == job.Spec.Image
	if !sameNodeAgent || !sameAttempt {
		return false
	}
	return ds.UID == grant.DaemonSetUID && managedNodeDaemonSet(ds) && fullyAvailable(ds, grant.Target)
}
