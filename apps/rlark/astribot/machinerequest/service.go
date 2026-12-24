// Package machinerequest judges what people ask of one machine and writes what is granted: that a robot rejoins or
// changes hands, that a stopped join is withdrawn, that the machine is forgotten, that a node is removed.
// station-controller acts on it.
package machinerequest

import (
	"context"
	"encoding/json"
	"net/http"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/utils/ptr"

	rlarkclient "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/typed/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// Service has the objects a request is judged by. Those by namespace hold a cluster's, in its agent namespace; the
// Operations of "" are every cluster's.
type Service struct {
	Machines, NodeClasses, RobotModels         dynamic.ResourceInterface
	Operations, Admissions, Enrollments, Nodes func(namespace string) dynamic.ResourceInterface
	NodeJoins                                  rlarkclient.NodeJoinInterface
	AgentNamespace                             func(ctx context.Context, clusterID string) (string, *refuse.Refusal)
}

var (
	errMachineNotJoined = refuse.New(http.StatusConflict, "MACHINE_NOT_JOINED", "machine is not joined to the requested cluster")
	errOperationLookup  = refuse.New(http.StatusBadGateway, "NODE_OPERATION_LOOKUP_FAILED", "node operation lookup failed")
	errNodeJoinLookup   = refuse.New(http.StatusBadGateway, "NODE_JOIN_LOOKUP_FAILED", "node join lookup failed")
)

func machineLookupRefusal(err error) *refuse.Refusal {
	if apierrors.IsNotFound(err) {
		return refuse.New(http.StatusNotFound, "MACHINE_NOT_FOUND", "machine not found")
	}
	return refuse.New(http.StatusBadGateway, "MACHINE_LOOKUP_FAILED", "machine lookup failed")
}

func admitOf(machine *stationv1alpha1.Machine) stationv1alpha1.MachineAdmit {
	return ptr.Deref(machine.Spec.Admit, stationv1alpha1.MachineAdmit{})
}

// specChange is what a rule makes of a Machine's spec, nothing when spec is nil.
type specChange struct {
	spec    map[string]any
	machine stationv1alpha1.Machine        // as changeSpec left it
	was     string                         // who held the robot (SetHolder)
	stopped *stationv1alpha1.NodeOperation // of the join taken back (Withdraw)
}

// changeSpec writes the change the rule makes of the Machine's spec, as long as nothing of the Machine changed since it
// was judged. Discovery and the Machine's reconciler write its status all the time, so a write that met only that is
// judged once more; a changed spec is another asker's. The error is why a change was not written.
func changeSpec(
	ctx context.Context, machines dynamic.ResourceInterface, machine stationv1alpha1.Machine,
	rule func(*stationv1alpha1.Machine) (specChange, *refuse.Refusal),
) (specChange, *refuse.Refusal, error) {
	for retried := false; ; retried = true {
		change, refused := rule(&machine)
		change.machine = machine
		if refused != nil || change.spec == nil {
			return change, refused, nil
		}
		patch, _ := json.Marshal(map[string]any{
			"metadata": map[string]any{"resourceVersion": machine.ResourceVersion}, "spec": change.spec,
		})
		written, err := machines.Patch(ctx, machine.Name, types.MergePatchType, patch, metav1.PatchOptions{})
		if err == nil {
			change.machine, err = typedobject.Decode[stationv1alpha1.Machine](written)
			return change, nil, err
		}
		latest, readErr := typedobject.Get[stationv1alpha1.Machine](ctx, machines, machine.Name)
		if readErr != nil {
			return change, nil, err
		}
		onlyStatusMoved := apierrors.IsConflict(err) && apiequality.Semantic.DeepEqual(latest.Spec, machine.Spec)
		change.machine, machine = latest, latest
		if retried || !onlyStatusMoved {
			return change, nil, err
		}
	}
}

// Joins are the NodeOperations and NodeJoins that join Machines, by the Machine: it keeps those of its earlier
// requests too.
func (s Service) Joins(ctx context.Context) (map[string][]*stations.MachineJoin, error) {
	ofMachines := metav1.ListOptions{LabelSelector: stationv1alpha1.MachineLabel}
	operations, err := typedobject.List[stationv1alpha1.NodeOperation](ctx, s.Operations(""), ofMachines)
	if err != nil {
		return nil, err
	}
	joinsOf := map[string][]*stations.MachineJoin{}
	for i := range operations {
		op := &operations[i]
		machine := op.Labels[stationv1alpha1.MachineLabel]
		joinsOf[machine] = append(joinsOf[machine], &stations.MachineJoin{
			Operation: op.Name, Generation: op.Annotations[stationv1alpha1.MachineRequestAnnotation],
			Phase: op.Status.Phase, Stage: op.Status.Stage, Action: op.Spec.Action, Holder: op.Spec.Holder,
		})
	}
	nodeJoins, err := s.NodeJoins.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for i := range nodeJoins.Items {
		join := &nodeJoins.Items[i]
		if machine := join.Labels[stationv1alpha1.MachineLabel]; machine != "" {
			joinsOf[machine] = append(joinsOf[machine], stations.MachineJoinFromNodeJoin(join))
		}
	}
	return joinsOf, nil
}

// ActiveOperations names the node's operations of the action that have not ended.
func (s Service) ActiveOperations(ctx context.Context, namespace, nodeName, action string) ([]string, error) {
	operations, err := typedobject.List[stationv1alpha1.NodeOperation](ctx, s.Operations(namespace), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var active []string
	for i := range operations {
		op := &operations[i]
		if op.Spec.Action == action && op.Spec.NodeName == nodeName && !stationv1alpha1.NodeOperationEnded(op.Status.Phase) {
			active = append(active, op.Name)
		}
	}
	return active, nil
}

// operationOf is a NodeOperation as the dynamic client has it; a phase is given only to one that is answered before it
// is made.
func operationOf(namespace, name, phase string, spec stationv1alpha1.NodeOperationSpec) *unstructured.Unstructured {
	operation, _ := typedobject.Encode(&stationv1alpha1.NodeOperation{
		TypeMeta:   metav1.TypeMeta{APIVersion: stationv1alpha1.GroupVersion.String(), Kind: "NodeOperation"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       spec, Status: stationv1alpha1.NodeOperationStatus{Phase: phase},
	})
	return operation
}
