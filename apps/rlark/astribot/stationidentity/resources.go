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
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sha256hex"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

// NodeOperationName is the name of the NodeOperation of a request within its cluster.
func NodeOperationName(clusterID, requestID string) string {
	return "node-op-" + sha256hex.Of([]byte(clusterID + "\x00" + requestID))[:32]
}

// Timestamp is t as the API writes it, "" when there is none.
func Timestamp(t *metav1.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// SetAnnotation sets an annotation of an object, typed or not.
func SetAnnotation(object metav1.Object, key, value string) {
	annotations := object.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[key] = value
	object.SetAnnotations(annotations)
}

// ReadSiteNetwork reads the SiteNetwork; an empty one when none is declared.
func ReadSiteNetwork(ctx context.Context, station dynamic.Interface) (*v1alpha1.SiteNetwork, error) {
	siteNetworks := station.Resource(SiteNetworkGVR).Namespace(identity.StationNamespace)
	network, err := typedobject.Get[v1alpha1.SiteNetwork](ctx, siteNetworks, "default")
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	return &network, nil
}

// IsIPv4 says whether address is an IPv4 address.
func IsIPv4(address string) bool {
	return net.ParseIP(address).To4() != nil
}
