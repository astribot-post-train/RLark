package clusterupgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var ErrBatchAuthority = errors.New("member can write upgrade approval resources or its permissions could not be verified")
var ErrManagedBaseline = errors.New("node Agent baseline has not converged")

type BatchGrantIssuer struct {
	Management client.Reader
	// ApprovedExecutor comes from the broker's operator-controlled inventory.
	ApprovedExecutor         func(cluster string, uid types.UID) (string, bool)
	CheckControllerOwnership func(ctx context.Context, namespace, childName, parentName string) error
}

// approve derives an immutable grant from the approved parent, its owned child
// and the live member baseline. The caller has already acquired the member lease.
func (i BatchGrantIssuer) approve(ctx context.Context, cluster *rlark.Cluster, member kubernetes.Interface, identity ExecutorIdentity, token string) (NodeImageGrant, error) {
	if identity.ChildName == "" {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	pinned, ok := i.ApprovedExecutor(cluster.Name, cluster.UID)
	if !ok {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	// Authenticate before resolving parent or disclosing member baseline.
	if err := VerifyExecutor(ctx, member, token, pinned, identity); err != nil {
		return NodeImageGrant{}, err
	}
	var child rlark.ClusterUpgradeJob
	if err := i.Management.Get(ctx, client.ObjectKey{Namespace: cluster.Name, Name: identity.ChildName}, &child); err != nil {
		return NodeImageGrant{}, err
	}
	owner := metav1.GetControllerOf(&child)
	if !activeChild(&child, cluster, owner) || child.UID != types.UID(identity.ChildUID) || child.Spec.Image != pinned {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	if err := i.CheckControllerOwnership(ctx, cluster.Name, child.Name, owner.Name); err != nil {
		return NodeImageGrant{}, err
	}
	var parent rlark.UpgradeJob
	if err := i.Management.Get(ctx, client.ObjectKey{Name: owner.Name}, &parent); err != nil {
		return NodeImageGrant{}, err
	}
	if parent.UID != owner.UID || parent.DeletionTimestamp != nil || parent.Status.CompletionTime != nil ||
		!batchSelects(parent.Spec, *cluster) {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	plan, err := ParseBatchPlan(parent.Spec)
	if err != nil {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	target, err := plan.ForCluster(*cluster)
	strategy := parent.Spec.Strategy
	childMatchesTarget := target.ExecutorImage == child.Spec.Image && target.DeployConfig == child.Spec.ConfigPatch &&
		strategy.AutoRollback == child.Spec.AutoRollback && strategy.TimeoutSeconds == child.Spec.TimeoutSeconds
	if err != nil || !target.Managed || !childMatchesTarget {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	deployment, nodeImage, err := parseImagePlan(target.DeployConfig, true)
	if err != nil {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	ds, err := managedBaseline(ctx, member, cluster)
	if err != nil {
		return NodeImageGrant{}, err
	}
	lifetime, err := managedGrantTTL(child.Spec.TimeoutSeconds)
	if err != nil {
		return NodeImageGrant{}, err
	}
	return NodeImageGrant{
		ClusterUID: cluster.UID, DaemonSetUID: ds.UID, ChildUID: child.UID,
		Before: cluster.Spec.NodeAgents.Image, Target: nodeImage, ExecutorImage: pinned, Deployment: deployment,
		Phase: NodeImageApproved, Expires: time.Now().Add(lifetime),
	}, nil
}

// managedBaseline returns the member's node Agent DaemonSet once it runs the
// Cluster's digest-pinned baseline on every node.
func managedBaseline(ctx context.Context, member kubernetes.Interface, cluster *rlark.Cluster) (*appsv1.DaemonSet, error) {
	if _, err := pinnedImage(cluster.Spec.NodeAgents.Image); err != nil {
		return nil, fmt.Errorf("node Agent baseline image must be pinned by digest")
	}
	ds, err := member.AppsV1().DaemonSets(Namespace).Get(ctx, nodeagent.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	baseline := NodeImageGrant{DaemonSetUID: ds.UID, Phase: NodeImageApplied, Target: cluster.Spec.NodeAgents.Image}
	ready, err := observeAvailableNodeAgents(ctx, member, ds, baseline)
	if err != nil {
		return nil, err
	}
	if !ownsNodeDaemonSet(ds, baseline) || !ready {
		return nil, ErrManagedBaseline
	}
	return ds, nil
}

// activeChild is a still-running ClusterUpgradeJob that the owning UpgradeJob
// created for exactly this Cluster.
func activeChild(child *rlark.ClusterUpgradeJob, cluster *rlark.Cluster, owner *metav1.OwnerReference) bool {
	running := child.Status.Phase == "" || child.Status.Phase == rlark.ClusterUpgradeJobPending || child.Status.Phase == rlark.ClusterUpgradeJobUpgrading
	forCluster := child.Annotations[ChildClusterUIDAnnotation] == string(cluster.UID) && child.Labels["rlark.io/cluster"] == cluster.Name
	ownedByUpgradeJob := owner != nil && owner.Kind == "UpgradeJob" && owner.APIVersion == rlark.GroupVersion.String()
	return running && child.DeletionTimestamp == nil && forCluster && ownedByUpgradeJob &&
		child.Spec.UpgradeJobName == owner.Name && child.Name == owner.Name+"-"+cluster.Name
}

func batchSelects(spec rlark.UpgradeJobSpec, cluster rlark.Cluster) bool {
	if len(spec.ClusterNames) > 0 {
		return slices.Contains(spec.ClusterNames, cluster.Name)
	}
	if spec.ClusterSelector == nil {
		return true
	}
	selector, err := metav1.LabelSelectorAsSelector(spec.ClusterSelector)
	return err == nil && selector.Matches(labels.Set(cluster.Labels))
}

// nodeImageGrantReceipt is kept until production confirms no Cluster carries
// a corrupt grant annotation; only such a Cluster needs the receipt to issue again.
const nodeImageGrantReceipt = "rlark.io/node-image-upgrade-receipt"

type grantReceipt struct {
	ClusterUID types.UID
	ChildUID   types.UID
	Expires    time.Time
}

func mayIssueGrant(cluster *rlark.Cluster, identity ExecutorIdentity, now time.Time) bool {
	existing := cluster.Annotations[NodeImageGrantAnnotation]
	if existing == "" {
		return true
	}
	var previous NodeImageGrant
	if json.Unmarshal([]byte(existing), &previous) == nil && previous.ChildUID != "" && !previous.Expires.IsZero() {
		return previous.ChildUID != types.UID(identity.ChildUID)
	}
	// Corrupt grants fail closed until a separately recorded, same-Cluster
	// receipt proves that the different previous attempt's window ended.
	var receipt grantReceipt
	return json.Unmarshal([]byte(cluster.Annotations[nodeImageGrantReceipt]), &receipt) == nil &&
		receipt.ClusterUID != "" && receipt.ClusterUID == cluster.UID && receipt.ChildUID != "" &&
		receipt.ChildUID != types.UID(identity.ChildUID) && !receipt.Expires.IsZero() && !now.Before(receipt.Expires)
}
