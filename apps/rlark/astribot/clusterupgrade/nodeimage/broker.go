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
	grant, daemonSet, issued, err := b.verifiedGrant(ctx, cluster, member, request, token)
	if err != nil {
		return imageResult{}, err
	}
	result := imageResult{Baseline: grant.baseline(), Phase: grant.Phase}
	switch request.Action {
	case readImage:
		if issued {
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

// verifiedGrant returns the authenticated executor's grant, which agrees with
// its request, and the live DaemonSet it is for. Any action but observing also
// issues a missing grant, even one that an operator removed; the caller stores it.
func (b broker) verifiedGrant(ctx context.Context, cluster *rlark.Cluster, member brokerMember, request imageRequest,
	token string) (grant imageGrant, daemonSet *appsv1.DaemonSet, issued bool, err error) {
	childUID := types.UID(request.Executor.ChildUID)
	grant, err = readGrant(cluster, childUID)
	issued = errors.Is(err, errNoGrant) && request.Action != observeRollout && mayIssueGrant(cluster, childUID)
	if issued {
		grant, err = imageGrant{ExecutorImage: member.ExecutorImage}, nil
	} else if err == nil && !time.Now().Before(grant.Expires) {
		err = errNoGrant
	}
	if err != nil {
		return imageGrant{}, nil, false, err
	}
	// Authenticate before resolving the parent or disclosing the member's baseline.
	if err := clusterupgrade.VerifyExecutor(ctx, member.client, token, grant.ExecutorImage, request.Executor); err != nil {
		return imageGrant{}, nil, false, err
	}
	daemonSet, err = member.client.AppsV1().DaemonSets(clusterupgrade.Namespace).Get(ctx, nodeagent.Name, metav1.GetOptions{})
	if err != nil {
		return imageGrant{}, nil, false, err
	}
	if issued {
		if grant, err = b.approve(ctx, cluster, member, request.Executor, daemonSet); err != nil {
			return imageGrant{}, nil, false, err
		}
	}
	if !request.agreesWith(grant) {
		return imageGrant{}, nil, false, errNoGrant
	}
	if daemonSet.UID != grant.DaemonSetUID || !managedNodeDaemonSet(daemonSet) {
		return imageGrant{}, nil, false, nodeagent.ErrImageDeclarationChanged
	}
	return grant, daemonSet, issued, nil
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
