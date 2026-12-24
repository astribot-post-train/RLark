package nodeimage

import (
	"context"
	"encoding/json"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/batchplan"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	appsv1 "k8s.io/api/apps/v1"
	authv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// approve derives an immutable grant from the approved parent, its owned child
// and the live member baseline. The caller has already acquired the member lease.
func (b broker) approve(ctx context.Context, cluster *rlark.Cluster, member brokerMember,
	identity clusterupgrade.ExecutorIdentity, token string) (imageGrant, error) {
	pinned := member.ExecutorImage
	// Authenticate before resolving parent or disclosing member baseline.
	if err := clusterupgrade.VerifyExecutor(ctx, member.client, token, pinned, identity); err != nil {
		return imageGrant{}, err
	}
	target, err := b.approvedTarget(ctx, cluster, identity, pinned)
	if err != nil {
		return imageGrant{}, err
	}
	ds, err := managedBaseline(ctx, member.client, cluster)
	if err != nil {
		return imageGrant{}, err
	}
	return imageGrant{
		ClusterUID: cluster.UID, DaemonSetUID: ds.UID, ChildUID: types.UID(identity.ChildUID),
		Before: cluster.Spec.NodeAgents.Image, Target: target.Images.NodeImage,
		ExecutorImage: pinned, Deployment: target.Images.Target,
		Phase: grantApproved, Expires: time.Now().Add(target.GrantLifetime),
	}, nil
}

// approvedTarget returns what the approved parent plans for this Cluster, once
// the executor's child still equals it.
func (b broker) approvedTarget(ctx context.Context, cluster *rlark.Cluster,
	identity clusterupgrade.ExecutorIdentity, pinned string) (batchplan.Target, error) {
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
	sameStrategy := strategy.AutoRollback == child.Spec.AutoRollback && strategy.TimeoutSeconds == child.Spec.TimeoutSeconds
	if !approvedImage || !sameStrategy || target.DeployConfig != child.Spec.ConfigPatch {
		return batchplan.Target{}, errNoGrant
	}
	return target, nil
}

// activeAttempt reads the executor's child and the UpgradeJob that owns it. Both must still run, and the member must
// not be able to write either.
func (b broker) activeAttempt(ctx context.Context, cluster *rlark.Cluster,
	identity clusterupgrade.ExecutorIdentity) (child rlark.ClusterUpgradeJob, parent rlark.UpgradeJob, err error) {
	if err = b.management.Get(ctx, client.ObjectKey{Namespace: cluster.Name, Name: identity.ChildName}, &child); err != nil {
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

// managedBaseline returns the member's node Agent DaemonSet once it runs the
// Cluster's baseline on every node. The batch plan has required a pinned digest.
func managedBaseline(ctx context.Context, member kubernetes.Interface, cluster *rlark.Cluster) (*appsv1.DaemonSet, error) {
	ds, err := member.AppsV1().DaemonSets(clusterupgrade.Namespace).Get(ctx, nodeagent.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	ready, err := observeAvailableNodeAgents(ctx, member, ds, cluster.Spec.NodeAgents.Image)
	if err != nil {
		return nil, err
	}
	if !managedNodeDaemonSet(ds) || !ready {
		return nil, clusterupgrade.ErrManagedBaseline
	}
	return ds, nil
}

// activeChild is a still-running ClusterUpgradeJob that the owning UpgradeJob
// created for exactly this Cluster. The name admits only one such child.
func activeChild(child *rlark.ClusterUpgradeJob, cluster *rlark.Cluster, owner *metav1.OwnerReference) bool {
	phase := child.Status.Phase
	running := phase == "" || phase == rlark.ClusterUpgradeJobPending || phase == rlark.ClusterUpgradeJobUpgrading
	ownedByUpgradeJob := owner != nil && owner.Kind == "UpgradeJob" && owner.APIVersion == rlark.GroupVersion.String()
	return running && child.DeletionTimestamp == nil && ownedByUpgradeJob &&
		child.Annotations[batchplan.ChildClusterUIDAnnotation] == string(cluster.UID) && child.Name == owner.Name+"-"+cluster.Name
}

// mayIssueGrant admits a first grant or one for another child. A damaged grant
// proves nothing about its attempt and blocks until an operator removes it.
func mayIssueGrant(cluster *rlark.Cluster, childUID types.UID) bool {
	existing := cluster.Annotations[grantAnnotation]
	if existing == "" {
		return true
	}
	var previous imageGrant
	readable := json.Unmarshal([]byte(existing), &previous) == nil && previous.ChildUID != "" && !previous.Expires.IsZero()
	return readable && previous.ChildUID != childUID
}
