package machinerequest

import (
	"context"
	"sort"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/classaccess"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// Listing is Machines, newest sighting first, and every class there is, by name.
type Listing struct {
	Classes map[string]stations.MachineClass `json:"classes"`
	Items   []stations.Machine               `json:"items"`
}

// List is the Machines of the site and in the phase, each of any when it is empty.
func (s Service) List(ctx context.Context, access classaccess.Service, site, phase string) (Listing, *refuse.Refusal) {
	var listing Listing
	machines, err := s.Machines.List(ctx, metav1.ListOptions{})
	if err != nil {
		return listing, refuse.Unavailable(refuse.MachineRequestFailed)
	}
	classes, err := typedobject.List[stationv1alpha1.NodeClass](ctx, s.NodeClasses, metav1.ListOptions{})
	if err != nil {
		return listing, refuse.Unavailable(refuse.NodeClassRequestFailed)
	}
	listing.Classes = map[string]stations.MachineClass{}
	for i := range classes {
		view := classView(&classes[i])
		if view.Access, err = access.Of(ctx, &classes[i]); err != nil {
			return listing, refuse.Unavailable("NodeClass access status request failed")
		}
		listing.Classes[classes[i].Name] = view
	}
	joins, err := s.Joins(ctx)
	if err != nil {
		return listing, refuse.Unavailable(refuse.OperationRequestFailed)
	}
	listing.Items = make([]stations.Machine, 0, len(machines.Items))
	for i := range machines.Items {
		view := stations.MachineView(&machines.Items[i], joins, listing.Classes)
		if (site == "" || view.Site == site) && (phase == "" || view.Phase == phase) {
			listing.Items = append(listing.Items, view)
		}
	}
	sort.SliceStable(listing.Items, func(i, j int) bool { return listing.Items[i].LastSeen > listing.Items[j].LastSeen })
	return listing, nil
}

// classView is what the list shows of a NodeClass, without its passwords.
func classView(class *stationv1alpha1.NodeClass) stations.MachineClass {
	view := stations.MachineClass{
		Kind: string(class.Spec.Kind), Model: class.Spec.Model, Labels: class.Spec.Labels, Taints: class.Spec.Taints,
		HasDiscovery:        class.Spec.Discovery != nil,
		HostKeyFingerprints: ptr.Deref(class.Spec.Discovery, stationv1alpha1.NodeClassDiscovery{}).HostKeyFingerprints,
	}
	if class.Spec.Naming != nil {
		view.Naming, _ = runtime.DefaultUnstructuredConverter.ToUnstructured(class.Spec.Naming)
	}
	return view
}
