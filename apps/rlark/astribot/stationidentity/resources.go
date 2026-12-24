package stationidentity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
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

// The rlinf.io resources Station API reads.
var (
	RLarkClusterGVR = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "clusters"}
	rlarkNodeGVR    = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "nodes"}
	addonGVR        = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "addons"}
)

// NodeOperationName is the name of the NodeOperation of a request within its cluster.
func NodeOperationName(clusterID, requestID string) string {
	digest := sha256.Sum256([]byte(clusterID + "\x00" + requestID))
	return "node-op-" + hex.EncodeToString(digest[:16])
}

// nestedString is the string at fields of object, "" when there is none.
func nestedString(object *unstructured.Unstructured, fields ...string) string {
	value, _, _ := unstructured.NestedString(object.Object, fields...)
	return value
}

// typed reads one of our own objects (or lists) into its API type. The API server has checked the object against
// the schema made from that type, so it converts.
func typed[T any](object map[string]interface{}) *T {
	var value T
	_ = runtime.DefaultUnstructuredConverter.FromUnstructured(object, &value)
	return &value
}

// untyped is a typed object as the dynamic client writes it.
func untyped(object any) *unstructured.Unstructured {
	content, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(object)
	return &unstructured.Unstructured{Object: content}
}

// timestamp is t as the API writes it, "" when there is none.
func timestamp(t *metav1.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func setAnnotation(object metav1.Object, key, value string) {
	annotations := object.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[key] = value
	object.SetAnnotations(annotations)
}

// ReadSiteNetwork reads the SiteNetwork; an empty one when none is declared.
func ReadSiteNetwork(ctx context.Context, station dynamic.Interface) (*unstructured.Unstructured, error) {
	network, err := station.Resource(SiteNetworkGVR).Namespace("station-system").Get(ctx, "default", metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return &unstructured.Unstructured{Object: map[string]interface{}{}}, nil
	}
	return network, err
}

// siteDiscovery is the discovery the SiteNetwork declares for the site; a disabled one when it declares none.
func siteDiscovery(network *v1alpha1.SiteNetwork, site string) v1alpha1.SiteNetworkDiscovery {
	for _, entry := range network.Spec.Sites {
		if entry.Name == site && entry.Discovery != nil {
			return *entry.Discovery
		}
	}
	return v1alpha1.SiteNetworkDiscovery{}
}
