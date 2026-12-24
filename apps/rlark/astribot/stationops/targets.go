package stationops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

var (
	clusterGVR    = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "clusters"}
	enrollmentGVR = schema.GroupVersionResource{Group: "station.rlark.io", Version: "v1alpha1", Resource: "networkenrollments"}
)

type MemberClients interface {
	MemberClient(context.Context, string) (kubernetes.Interface, error)
}

// KubernetesTargets verifies the enrollment and the actual Kubernetes Node.
// The member client used here only needs to read Nodes.
type KubernetesTargets struct {
	Management dynamic.Interface
	Members    MemberClients
	Scope      coreclient.ConfigMapInterface
}

func (k KubernetesTargets) Resolve(ctx context.Context, target Target) (string, error) {
	members, err := k.members(ctx)
	if err != nil {
		return "", err
	}
	index := slices.IndexFunc(members, func(m member) bool { return m.ID == target.ClusterID })
	if index < 0 {
		return "", ErrTarget
	}
	namespace := members[index].Namespace
	raw, err := k.Management.Resource(enrollmentGVR).Namespace(namespace).Get(ctx, target.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", ErrTarget
	}
	if err != nil {
		return "", fmt.Errorf("read station enrollment: %w", err)
	}
	enrollment, err := stations.Typed[stationv1alpha1.NetworkEnrollment](raw)
	if err != nil || !enrolledAs(&enrollment, target) {
		return "", ErrTarget
	}
	member, err := k.Members.MemberClient(ctx, target.ClusterID)
	if errors.Is(err, stationidentity.ErrClusterNotRegistered) {
		return "", ErrTarget
	}
	if err != nil {
		return "", fmt.Errorf("open registered member: %w", err)
	}
	node, err := member.CoreV1().Nodes().Get(ctx, target.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", ErrTarget
	}
	if err != nil {
		return "", fmt.Errorf("read current member node: %w", err)
	}
	if string(node.UID) != target.NodeUID || !operableS1U(node) {
		return "", ErrTarget
	}
	return namespace, nil
}

// enrolledAs says whether the record is the live enrollment of exactly this Node.
func enrolledAs(enrollment *stationv1alpha1.NetworkEnrollment, target Target) bool {
	return stations.EnrollmentOf(enrollment, target.ClusterID, target.NodeUID) && enrollment.DeletionTimestamp == nil &&
		enrollment.Status.Phase == stationv1alpha1.NetworkEnrollmentEnrolled
}

// members are the registered clusters in scope whose agent namespace is theirs alone, by ID.
func (k KubernetesTargets) members(ctx context.Context) ([]member, error) {
	scope, err := ReadMemberScope(ctx, k.Scope)
	if err != nil {
		return nil, err
	}
	clusters, err := k.Management.Resource(clusterGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list station clusters: %w", err)
	}
	decoded := make([]rlarkv1alpha1.Cluster, 0, len(clusters.Items))
	for i := range clusters.Items {
		cluster, err := stations.Typed[rlarkv1alpha1.Cluster](&clusters.Items[i])
		if err != nil {
			continue
		}
		decoded = append(decoded, cluster)
	}
	result := make([]member, 0, len(decoded))
	for _, cluster := range decoded {
		namespace := cluster.Spec.AgentNamespace
		active := namespace != "" && !cluster.Spec.Delisted && cluster.DeletionTimestamp == nil
		if active && scope.Allows(cluster.Name, string(cluster.UID)) && stations.OwnsNamespaceAlone(decoded, cluster.Name, namespace) {
			name := cmp.Or(cluster.Spec.DisplayName, cluster.Name)
			result = append(result, member{ID: cluster.Name, Name: name, Namespace: namespace})
		}
	}
	slices.SortFunc(result, func(a, b member) int { return strings.Compare(a.ID, b.ID) })
	return result, nil
}
