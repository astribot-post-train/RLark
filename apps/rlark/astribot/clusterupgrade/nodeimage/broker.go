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

type imageAction string

const (
	readImage      imageAction = "read"
	applyImage     imageAction = "apply"
	restoreImage   imageAction = "rollback"
	observeRollout imageAction = "observe"
)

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
	Baseline NodeAgentTarget `json:"baseline"`
	Phase    grantPhase      `json:"phase"`
	Ready    bool            `json:"ready"`
}

// Execute re-reads and authorizes every operation. The worker supplies identity
// and direction. The images it names are only compared with the approved ones.
// A grant write that loses the Cluster resourceVersion race re-reads and re-authorizes.
// Any action but observing also issues a missing grant, even one that an operator removed.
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
	grant, err := readGrant(cluster, types.UID(request.Executor.ChildUID))
	issue := errors.Is(err, errGrantMissing) && request.Action != observeRollout
	if err != nil && !issue {
		return imageResult{}, err
	}
	var daemonSet *appsv1.DaemonSet
	if issue {
		grant, err = b.approve(ctx, cluster, member, request, token)
	} else {
		daemonSet, err = grant.verify(ctx, member, request, token)
	}
	if err != nil {
		return imageResult{}, err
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

// verify authenticates the executor of a stored grant and returns the live DaemonSet that the grant is for.
func (g imageGrant) verify(ctx context.Context, member brokerMember, request imageRequest,
	token string) (*appsv1.DaemonSet, error) {
	if !time.Now().Before(g.Expires) {
		return nil, errNoGrant
	}
	daemonSet, err := member.nodeAgentsFor(ctx, request.Executor, g.ExecutorImage, token)
	if err != nil {
		return nil, err
	}
	if !request.agreesWith(g) {
		return nil, errNoGrant
	}
	if daemonSet.UID != g.DaemonSetUID || !managedNodeDaemonSet(daemonSet) {
		return nil, nodeagent.ErrImageDeclarationChanged
	}
	return daemonSet, nil
}

// nodeAgentsFor authenticates the executor before anything of its attempt or its member's baseline is read.
func (m brokerMember) nodeAgentsFor(ctx context.Context, executor clusterupgrade.ExecutorIdentity,
	image, token string) (*appsv1.DaemonSet, error) {
	if err := clusterupgrade.VerifyExecutor(ctx, m.client, token, image, executor); err != nil {
		return nil, err
	}
	return m.client.AppsV1().DaemonSets(clusterupgrade.Namespace).Get(ctx, nodeagent.Name, metav1.GetOptions{})
}

// member refuses a Cluster that was replaced under the name in the inventory.
func (b broker) member(cluster *rlark.Cluster) (brokerMember, error) {
	member, found := b.members[cluster.Name]
	if !found || member.ClusterUID != cluster.UID {
		return brokerMember{}, errNoGrant
	}
	return member, nil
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

func (b broker) storeGrant(ctx context.Context, cluster *rlark.Cluster, grant imageGrant) error {
	payload, _ := json.Marshal(grant)
	updated := cluster.DeepCopy()
	updated.Spec.NodeAgents.Image = declaredImage(grant)
	updated.Annotations[grantAnnotation] = string(payload)
	// A late apply cannot race a rollback. Their grant and image updates use
	// the same Cluster resourceVersion, even if the rollback is a no-op.
	return b.management.Update(ctx, updated)
}
