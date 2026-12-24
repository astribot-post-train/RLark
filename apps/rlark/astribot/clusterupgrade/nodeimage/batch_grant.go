package nodeimage

import (
	"context"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/batchplan"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	authv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// approve derives an immutable grant from the approved parent, its owned child
// and the live member baseline. The caller stores it.
func (b broker) approve(ctx context.Context, cluster *rlark.Cluster, member brokerMember, request imageRequest,
	token string) (imageGrant, error) {
	ds, err := member.nodeAgentsFor(ctx, request.Executor, member.ExecutorImage, token)
	if err != nil {
		return imageGrant{}, err
	}
	target, err := b.approvedTarget(ctx, cluster, request.Executor, member.ExecutorImage)
	if err != nil {
		return imageGrant{}, err
	}
	// The batch plan has required a pinned digest of the baseline.
	converged, err := observeAvailableNodeAgents(ctx, member.client, ds, cluster.Spec.NodeAgents.Image)
	if err != nil {
		return imageGrant{}, err
	}
	if !managedNodeDaemonSet(ds) || !converged {
		return imageGrant{}, clusterupgrade.ErrManagedBaseline
	}
	grant := imageGrant{
		DaemonSetUID: ds.UID, ChildUID: types.UID(request.Executor.ChildUID), ExecutorImage: member.ExecutorImage,
		Baseline: NodeAgentTarget{ClusterUID: string(cluster.UID), Before: cluster.Spec.NodeAgents.Image},
		Plan:     target.Images,
		Phase:    grantApproved, Expires: time.Now().Add(target.GrantLifetime),
	}
	if !request.agreesWith(grant) {
		return imageGrant{}, errNoGrant
	}
	return grant, nil
}

// approvedTarget returns what the approved parent plans for this Cluster, once
// the executor's child still equals it.
func (b broker) approvedTarget(ctx context.Context, cluster *rlark.Cluster,
	identity memberlease.ExecutorIdentity, pinned string) (batchplan.Target, error) {
	child, parent, err := b.activeAttempt(ctx, cluster, identity)
	if err != nil {
		return batchplan.Target{}, err
	}
	plan, err := batchplan.Parse(parent.Spec)
	if err != nil || !plan.Selects(*cluster) {
		return batchplan.Target{}, errNoGrant
	}
	target, err := plan.ForCluster(*cluster)
	if err != nil || !target.Managed {
		return batchplan.Target{}, errNoGrant
	}
	strategy := parent.Spec.Strategy
	approvedImage := target.ExecutorImage == pinned && child.Spec.Image == pinned
	sameStrategy := strategy.AutoRollback == child.Spec.AutoRollback &&
		strategy.TimeoutSeconds == child.Spec.TimeoutSeconds
	if !approvedImage || !sameStrategy || target.DeployConfig != child.Spec.ConfigPatch {
		return batchplan.Target{}, errNoGrant
	}
	return target, nil
}

// activeAttempt reads the executor's child and the UpgradeJob that owns it. Both must still run, and the member must
// not be able to write either.
func (b broker) activeAttempt(ctx context.Context, cluster *rlark.Cluster,
	identity memberlease.ExecutorIdentity) (child rlark.ClusterUpgradeJob, parent rlark.UpgradeJob, err error) {
	childKey := client.ObjectKey{Namespace: cluster.Name, Name: identity.ChildName}
	if err = b.management.Get(ctx, childKey, &child); err != nil {
		return child, parent, err
	}
	owner := metav1.GetControllerOf(&child)
	if !activeChild(&child, cluster, owner) || child.UID != types.UID(identity.ChildUID) {
		return child, parent, errNoGrant
	}
	if err = verifyBatchWriters(ctx, b.authorizer, cluster.Name, child.Name, owner.Name); err != nil {
		return child, parent, err
	}
	if err = b.management.Get(ctx, client.ObjectKey{Name: owner.Name}, &parent); err != nil {
		return child, parent, err
	}
	if parent.UID != owner.UID || parent.DeletionTimestamp != nil || parent.Status.CompletionTime != nil {
		return child, parent, errNoGrant
	}
	return child, parent, nil
}

// Effective permissions can differ from the role templates. Old Agents must
// refresh their roles before the management plane can trust child provenance.
func verifyBatchWriters(ctx context.Context, management kubernetes.Interface, namespace, child, parent string) error {
	identity := "system:serviceaccount:" + namespace + ":" + apis.RLarkAgentServiceAccountName
	groups := []string{"system:serviceaccounts", "system:serviceaccounts:" + namespace, "system:authenticated"}
	for _, target := range []authv1.ResourceAttributes{
		{Resource: "clusterupgradejobs", Namespace: namespace, Name: child},
		{Resource: "upgradejobs", Name: parent},
		{Resource: "clusters", Name: namespace},
	} {
		target.Group = rlark.GroupVersion.Group
		for _, verb := range []string{"create", "update", "patch", "delete", "deletecollection"} {
			attributes := target
			attributes.Verb = verb
			if verb == "create" || verb == "deletecollection" {
				attributes.Name = ""
			}
			sar, err := management.AuthorizationV1().SubjectAccessReviews().Create(ctx, &authv1.SubjectAccessReview{
				Spec: authv1.SubjectAccessReviewSpec{User: identity, Groups: groups, ResourceAttributes: &attributes},
			}, metav1.CreateOptions{})
			if err != nil {
				return err
			}
			if sar.Status.Allowed || sar.Status.EvaluationError != "" {
				return clusterupgrade.ErrBatchAuthority
			}
		}
	}
	return nil
}

// activeChild is a still-running ClusterUpgradeJob that the owning UpgradeJob
// created for exactly this Cluster. The name admits only one such child.
func activeChild(child *rlark.ClusterUpgradeJob, cluster *rlark.Cluster, owner *metav1.OwnerReference) bool {
	phase := child.Status.Phase
	running := phase == "" || phase == rlark.ClusterUpgradeJobPending || phase == rlark.ClusterUpgradeJobUpgrading
	ownedByUpgradeJob := owner != nil && owner.Kind == "UpgradeJob" && owner.APIVersion == rlark.GroupVersion.String()
	forCluster := child.Annotations[batchplan.ChildClusterUIDAnnotation] == string(cluster.UID)
	return running && child.DeletionTimestamp == nil && ownedByUpgradeJob && forCluster &&
		child.Name == owner.Name+"-"+cluster.Name
}
