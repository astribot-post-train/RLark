// Package stationidentity is what the programs of the station network share: the resources they keep, the proof of which
// Node a Pod runs on, and what a node reports. The station agent is stationagent, Station API stationapi, the codes that
// admit machines nodeadmission and the Gateway's way to Station API stationclient.
package stationidentity

import (
	"context"
	"net"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

// Timestamp is t as the API writes it, "" when there is none.
func Timestamp(t *metav1.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// SiteNetworkName is the one SiteNetwork's, in the station namespace.
const SiteNetworkName = "default"

// StoredSiteNetwork reads the SiteNetwork, as it is stored and as its type.
func StoredSiteNetwork(ctx context.Context, siteNetworks dynamic.ResourceInterface) (*unstructured.Unstructured, v1alpha1.SiteNetwork, error) {
	stored, err := siteNetworks.Get(ctx, SiteNetworkName, metav1.GetOptions{})
	if err != nil {
		return nil, v1alpha1.SiteNetwork{}, err
	}
	network, err := typedobject.Decode[v1alpha1.SiteNetwork](stored)
	return stored, network, err
}

// ReadSiteNetwork reads the SiteNetwork; an empty one when none is declared.
func ReadSiteNetwork(ctx context.Context, station dynamic.Interface) (*v1alpha1.SiteNetwork, error) {
	_, network, err := StoredSiteNetwork(ctx, station.Resource(SiteNetworkGVR).Namespace(identity.StationNamespace))
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	return &network, nil
}

func IsIPv4(address string) bool {
	return net.ParseIP(address).To4() != nil
}
