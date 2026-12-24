package stationops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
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

// Station is a robot whose registration and Node were just verified.
type Station struct {
	Target
	Namespace string
	Node      *corev1.Node
	Client    kubernetes.Interface
}

func (k KubernetesTargets) Resolve(ctx context.Context, target Target) (string, error) {
	station, err := k.station(ctx, target, "")
	return station.Namespace, err
}

// station verifies the target. An agent namespace, when given, must be its cluster's, and names the cluster of a target
// without one.
func (k KubernetesTargets) station(ctx context.Context, target Target, namespace string) (Station, error) {
	members, err := k.members(ctx)
	if err != nil {
		return Station{}, err
	}
	index := slices.IndexFunc(members, func(m member) bool {
		if target.ClusterID == "" {
			return m.Namespace == namespace
		}
		return m.ID == target.ClusterID && (namespace == "" || m.Namespace == namespace)
	})
	if index < 0 {
		return Station{}, ErrTarget
	}
	target.ClusterID, namespace = members[index].ID, members[index].Namespace
	enrollment, err := stations.RegisteredStation(ctx, k.Management, target.ClusterID, namespace, target.Name, target.NodeUID)
	if apierrors.IsNotFound(err) || errors.Is(err, stations.ErrStationReplaced) {
		return Station{}, ErrTarget
	}
	if err != nil {
		return Station{}, fmt.Errorf("read station enrollment: %w", err)
	}
	if enrollment.DeletionTimestamp != nil || enrollment.Status.Phase != stationv1alpha1.NetworkEnrollmentEnrolled {
		return Station{}, ErrTarget
	}
	client, node, err := k.memberNode(ctx, target)
	if err != nil {
		return Station{}, err
	}
	return Station{Target: target, Namespace: namespace, Node: node, Client: client}, nil
}

// memberNode opens the target's cluster and reads its Node, which must be the target's instance and operable.
func (k KubernetesTargets) memberNode(ctx context.Context, target Target) (kubernetes.Interface, *corev1.Node, error) {
	client, err := k.Members.MemberClient(ctx, target.ClusterID)
	if errors.Is(err, stationidentity.ErrClusterNotRegistered) {
		return nil, nil, ErrTarget
	}
	if err != nil {
		return nil, nil, fmt.Errorf("open registered member: %w", err)
	}
	node, err := MemberRobot{Nodes: client.CoreV1().Nodes(), Name: target.Name}.read(ctx, target.NodeUID)
	if apierrors.IsNotFound(err) || errors.Is(err, ErrTarget) {
		return nil, nil, ErrTarget
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read current member node: %w", err)
	}
	return client, node, nil
}

// members are the registered clusters in scope whose agent namespace is theirs alone, by ID.
func (k KubernetesTargets) members(ctx context.Context) ([]member, error) {
	scope, err := ReadMemberScope(ctx, k.Scope)
	if err != nil {
		return nil, err
	}
	clusters, err := typedobject.List[rlarkv1alpha1.Cluster](ctx, k.Management.Resource(stationresource.RLarkClusterGVR), metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list station clusters: %w", err)
	}
	result := make([]member, 0, len(clusters))
	for _, cluster := range clusters {
		namespace := cluster.Spec.AgentNamespace
		active := namespace != "" && !cluster.Spec.Delisted && cluster.DeletionTimestamp == nil
		if active && scope.Allows(cluster.Name, string(cluster.UID)) && rlarkv1alpha1.OwnsNamespaceAlone(clusters, cluster.Name, namespace) {
			name := cmp.Or(cluster.Spec.DisplayName, cluster.Name)
			result = append(result, member{ID: cluster.Name, Name: name, Namespace: namespace})
		}
	}
	slices.SortFunc(result, func(a, b member) int { return strings.Compare(a.ID, b.ID) })
	return result, nil
}
