package stationidentity

import (
	"encoding/json"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	stationnetwork "github.com/rlinf/rlark/astribot/station/network"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

const (
	// DiscoveryScanLifetime bounds the time Hubs have to return a scan.
	DiscoveryScanLifetime         = 5 * time.Minute
	discoveryScanPrefix           = "discovery-scan.station.rlark.io/"
	discoveryScanResultAnnotation = "station.rlark.io/discovery-scan-result"
)

// DiscoveryScan is the latest one-shot scan for a site. Its target Hub UIDs are captured at acceptance so a
// replacement enrollment cannot complete it.
type DiscoveryScan struct {
	ID        string      `json:"id"`
	StartedAt time.Time   `json:"startedAt"`
	Hubs      []types.UID `json:"hubs"`
}

// DiscoveryScanFor reads the site's latest operation from SiteNetwork metadata.
func DiscoveryScanFor(network metav1.Object, site string) (DiscoveryScan, error) {
	var scan DiscoveryScan
	if value := network.GetAnnotations()[discoveryScanPrefix+site]; value != "" {
		if err := json.Unmarshal([]byte(value), &scan); err != nil {
			return DiscoveryScan{}, err
		}
	}
	return scan, nil
}

// StoreDiscoveryScan sets the latest operation for a site on the object to be updated with its resource version.
func StoreDiscoveryScan(network *unstructured.Unstructured, site string, scan DiscoveryScan) {
	value, _ := json.Marshal(scan)
	_ = unstructured.SetNestedField(network.Object, string(value), "metadata", "annotations", discoveryScanPrefix+site)
}

// DiscoveryScanHubSite returns the site of an enrolled Hub with a tunnel.
func DiscoveryScanHubSite(hub *v1alpha1.NetworkEnrollment) string {
	status := hub.Status
	if status.Role != string(stationnetwork.RoleHub) || status.Phase != v1alpha1.NetworkEnrollmentEnrolled || status.TunnelAddress == "" {
		return ""
	}
	return status.Site
}

// DiscoveryScanHubResult is the result recorded by Station API for the given run.
func DiscoveryScanHubResult(hub metav1.Object, id string) (done, failed bool) {
	value := hub.GetAnnotations()[discoveryScanResultAnnotation]
	return value == id+":ok" || value == id+":failed", value == id+":failed"
}

// SetDiscoveryScanHubResult records on the Hub's enrollment how the given run ended.
func SetDiscoveryScanHubResult(hub *v1alpha1.NetworkEnrollment, id string, failed bool) {
	result := ":ok"
	if failed {
		result = ":failed"
	}
	metav1.SetMetaDataAnnotation(&hub.ObjectMeta, discoveryScanResultAnnotation, id+result)
}
