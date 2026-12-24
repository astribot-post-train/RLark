package stationops

import (
	"context"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// stationView is an enrollment as the console reads it.
type stationView struct {
	Metadata stationMetadata `json:"metadata"`
	Spec     stationSpec     `json:"spec"`
	Status   stationStatus   `json:"status"`
}

type stationMetadata struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	UID       string `json:"uid,omitempty"`
}

type stationSpec struct {
	ClusterID string `json:"clusterID"`
	NodeUID   string `json:"nodeUID"`
}

type stationStatus struct {
	Node stationNode `json:"node"`
}

// stationNode is what the station's Node says of the robot, and which commands its device takes.
type stationNode struct {
	State         string `json:"state"`
	PowerState    string `json:"powerState,omitempty"`
	ControlsReady bool   `json:"controlsReady"`
	HoldReady     bool   `json:"holdReady"`
	RestartReady  bool   `json:"restartReady"`
}

type member struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Namespace string `json:"agentNamespace"`
}

// inventory lists the stations of the clusters in scope, or of the one named filter, in the order of stationOrder.
func (h ReadRoutes) inventory(ctx context.Context, filter string) ([]stationView, error) {
	members, err := h.Targets.members(ctx)
	if err != nil {
		return nil, err
	}
	if filter != "" {
		members = slices.DeleteFunc(members, func(cluster member) bool { return cluster.ID != filter })
		if len(members) == 0 {
			return nil, ErrTarget
		}
	}
	clusterViews := make([][]stationView, len(members))
	group, ctx := errgroup.WithContext(ctx)
	for i, cluster := range members {
		group.Go(func() error {
			views, err := h.enrollmentViews(ctx, cluster, h.memberNodes(ctx, cluster.ID))
			clusterViews[i] = views
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	result := append([]stationView{}, slices.Concat(clusterViews...)...) // never nil: no stations are [] to the console
	slices.SortFunc(result, func(a, b stationView) int { return strings.Compare(stationOrder(a), stationOrder(b)) })
	return result, nil
}

// memberNodes reads a cluster's current Nodes; an unreachable member returns an empty map so its enrollments show Offline.
// One that hangs is given up well within the server's 15 s write timeout.
func (h ReadRoutes) memberNodes(ctx context.Context, clusterID string) map[string]*corev1.Node {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	nodes := map[string]*corev1.Node{}
	client, err := h.Targets.Members.MemberClient(ctx, clusterID)
	if err != nil {
		return nodes
	}
	list, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nodes
	}
	for i := range list.Items {
		nodes[list.Items[i].Name] = &list.Items[i]
	}
	return nodes
}

func (h ReadRoutes) enrollmentViews(ctx context.Context, cluster member, nodes map[string]*corev1.Node) ([]stationView, error) {
	resource := h.Targets.Management.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(cluster.Namespace)
	options := metav1.ListOptions{Limit: 250}
	var views []stationView
	for {
		records, err := resource.List(ctx, options)
		if err != nil {
			return nil, err
		}
		for i := range records.Items {
			record, err := typedobject.Decode[stationv1alpha1.NetworkEnrollment](&records.Items[i])
			if err == nil && !record.Spec.Retired && record.DeletionTimestamp == nil && record.Spec.ClusterID == cluster.ID {
				views = append(views, stationViewOf(cluster, &record, nodes[record.Name]))
			}
		}
		if options.Continue = records.GetContinue(); options.Continue == "" {
			return views, nil
		}
	}
}

func stationViewOf(cluster member, record *stationv1alpha1.NetworkEnrollment, node *corev1.Node) stationView {
	return stationView{
		Metadata: stationMetadata{Name: record.Name, Namespace: cluster.Namespace, UID: string(record.UID)},
		Spec:     stationSpec{ClusterID: cluster.ID, NodeUID: record.Spec.NodeUID},
		Status:   stationStatus{Node: stationNodeOf(record, node)},
	}
}

// stationNodeOf is Bound only when the enrollment's current Node is an enrolled, ready S1U that RLark drives; Conflict
// when the Node was replaced.
func stationNodeOf(record *stationv1alpha1.NetworkEnrollment, node *corev1.Node) stationNode {
	if node == nil || node.DeletionTimestamp != nil {
		return stationNode{State: "Offline"}
	}
	uid := record.Spec.NodeUID
	if string(node.UID) != uid {
		return stationNode{State: "Conflict"}
	}
	ready := slices.ContainsFunc(node.Status.Conditions, func(c corev1.NodeCondition) bool {
		return c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue
	})
	if record.Status.Phase != stationv1alpha1.NetworkEnrollmentEnrolled || !operableS1U(node) || !ready {
		return stationNode{State: "Offline"}
	}
	bound := stationNode{
		State:         "Bound",
		ControlsReady: node.Labels[stationControlReady] == uid,
		HoldReady:     node.Labels[stationHoldReady] == uid,
		RestartReady:  node.Labels[stationRestartReady] == uid,
	}
	switch state := node.Labels[stations.RobotPowerStateLabel]; state {
	case "off", "powered", "ready", "estop", "fault":
		bound.PowerState = state
	}
	return bound
}

func stationOrder(station stationView) string {
	return station.Spec.ClusterID + "/" + station.Metadata.Name
}
