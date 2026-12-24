package stations

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/utils/ptr"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

type robotModelReferenceCounts struct {
	NodeClasses    int `json:"nodeClasses"`
	Nodes          int `json:"nodes"`
	Machines       int `json:"machines"`
	NodeAdmissions int `json:"nodeAdmissions"`
	NodeJoins      int `json:"nodeJoins"`
}

// robotModelReferences counts references per model name. An object without a model counts under "", which no
// RobotModel is named.
type robotModelReferences map[string]*robotModelReferenceCounts

func (references robotModelReferences) of(model string) *robotModelReferenceCounts {
	if references[model] == nil {
		references[model] = &robotModelReferenceCounts{}
	}
	return references[model]
}

// allReferences lists each referencing resource once.
func (r RobotModelRoutes) allReferences(ctx context.Context) (robotModelReferences, error) {
	references := robotModelReferences{}
	for _, count := range []func(context.Context, robotModelReferences) error{
		r.countNodeClasses, r.countNodes, r.countMachines, r.countNodeAdmissions, r.countNodeJoins,
	} {
		if err := count(ctx, references); err != nil {
			return nil, err
		}
	}
	return references, nil
}

// visitAll lists the objects of a resource and visits each.
func visitAll[T any](ctx context.Context, resource dynamic.ResourceInterface, visit func(T)) error {
	objects, err := typedobject.List[T](ctx, resource, metav1.ListOptions{})
	for _, object := range objects {
		visit(object)
	}
	return err
}

func (r RobotModelRoutes) countNodeClasses(ctx context.Context, references robotModelReferences) error {
	return visitAll(ctx, r.Station.Resource(stationidentity.NodeClassGVR), func(class stationv1alpha1.NodeClass) {
		references.of(class.Spec.Model).NodeClasses++
	})
}

// countNodes counts the site nodes of each model, each once, by its Node or its NetworkEnrollment.
func (r RobotModelRoutes) countNodes(ctx context.Context, references robotModelReferences) error {
	type nodeOfModel struct{ model, namespace, name string }
	seen := map[nodeOfModel]bool{}
	err := visitAll(ctx, r.Station.Resource(stationidentity.RLarkNodeGVR), func(node metav1.PartialObjectMetadata) {
		seen[nodeOfModel{node.Labels[stationv1alpha1.RobotModelLabel], node.Namespace, node.Name}] = true
	})
	if err != nil {
		return err
	}
	err = visitAll(ctx, r.Station.Resource(stationidentity.NetworkEnrollmentGVR), func(enrollment stationv1alpha1.NetworkEnrollment) {
		seen[nodeOfModel{enrollment.Labels[stationv1alpha1.RobotModelLabel], enrollment.Namespace, enrollment.Name}] = true
		if observation := enrollment.Status.Observation; observation != nil && observation.Identity != nil {
			seen[nodeOfModel{observation.Identity.Model, enrollment.Namespace, enrollment.Name}] = true
		}
	})
	for node := range seen {
		references.of(node.model).Nodes++
	}
	return err
}

// countMachines counts a Machine for the model it is admitted as and for another one it is observed as.
func (r RobotModelRoutes) countMachines(ctx context.Context, references robotModelReferences) error {
	machines := r.Station.Resource(stationidentity.MachineGVR).Namespace(identity.StationNamespace)
	return visitAll(ctx, machines, func(machine stationv1alpha1.Machine) {
		admitted := ptr.Deref(machine.Spec.Admit, stationv1alpha1.MachineAdmit{}).Model
		observed := ptr.Deref(machine.Status.ObservedIdentity, stationv1alpha1.NodeIdentityObservation{}).Model
		references.of(admitted).Machines++
		if observed != admitted {
			references.of(observed).Machines++
		}
	})
}

func (r RobotModelRoutes) countNodeAdmissions(ctx context.Context, references robotModelReferences) error {
	return visitAll(ctx, r.Station.Resource(stationidentity.NodeAdmissionGVR), func(admission stationv1alpha1.NodeAdmission) {
		references.of(ptr.Deref(admission.Spec.Machine, stationv1alpha1.NodeMachine{}).Model).NodeAdmissions++
	})
}

func (r RobotModelRoutes) countNodeJoins(ctx context.Context, references robotModelReferences) error {
	joins, err := r.NodeJoins().List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	for _, join := range joins.Items {
		references.of(join.Annotations[rlarkv1alpha1.NodeJoinModelAnnotation]).NodeJoins++
	}
	return nil
}
