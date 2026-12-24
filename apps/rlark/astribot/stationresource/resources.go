// Package stationresource is the resources the programs of the station network keep and what is read of them alike: their
// names, the SiteNetwork, a node's network and what a new control plane handed over.
package stationresource

import (
	"context"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
)

// The station.rlark.io resources, as dynamic clients name them.
var (
	MachineGVR           = v1alpha1.GroupVersion.WithResource("machines")
	NetworkEnrollmentGVR = v1alpha1.GroupVersion.WithResource("networkenrollments")
	NodeAdmissionGVR     = v1alpha1.GroupVersion.WithResource("nodeadmissions")
	NodeClassGVR         = v1alpha1.GroupVersion.WithResource("nodeclasses")
	NodeOperationGVR     = v1alpha1.GroupVersion.WithResource("nodeoperations")
	SiteNetworkGVR       = v1alpha1.GroupVersion.WithResource("sitenetworks")
)

// The rlinf.io resources read through a dynamic client.
var (
	RLarkClusterGVR = rlarkv1alpha1.GroupVersion.WithResource("clusters")
	RLarkNodeGVR    = rlarkv1alpha1.GroupVersion.WithResource("nodes")
	RLarkAddonGVR   = rlarkv1alpha1.GroupVersion.WithResource("addons")
)

// SiteNetworkName is the one SiteNetwork's, in the station namespace.
const SiteNetworkName = "default"

// ReadSiteNetwork reads the one SiteNetwork; its error is the API's own.
func ReadSiteNetwork(ctx context.Context, management dynamic.Interface) (*v1alpha1.SiteNetwork, error) {
	siteNetworks := management.Resource(SiteNetworkGVR).Namespace(identity.StationNamespace)
	network, err := typedobject.Get[v1alpha1.SiteNetwork](ctx, siteNetworks, SiteNetworkName)
	return &network, err
}

// SiteNetworkOrEmpty is ReadSiteNetwork, an empty one when none is declared.
func SiteNetworkOrEmpty(ctx context.Context, management dynamic.Interface) (*v1alpha1.SiteNetwork, error) {
	network, err := ReadSiteNetwork(ctx, management)
	if apierrors.IsNotFound(err) {
		err = nil
	}
	return network, err
}
