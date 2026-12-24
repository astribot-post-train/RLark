// Package discoveryscan keeps the scans of the sites' networks: the one asked for on the SiteNetwork, and how each
// Hub ended it on the Hub's enrollment.
package discoveryscan

import (
	"encoding/json"
	"maps"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	stationnetwork "github.com/rlinf/rlark/astribot/station/network"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	// Lifetime bounds the time Hubs have to return a scan.
	Lifetime = 5 * time.Minute

	annotationPrefix = "discovery-scan.station.rlark.io/"
	resultAnnotation = "station.rlark.io/discovery-scan-result"
)

// Scan is the latest one-shot scan for a site. Its target Hub UIDs are captured at acceptance so a replacement
// enrollment cannot complete it.
type Scan struct {
	ID        string      `json:"id"`
	StartedAt time.Time   `json:"startedAt"`
	Hubs      []types.UID `json:"hubs"`
}

// Of reads the site's latest operation from SiteNetwork metadata.
func Of(network metav1.Object, site string) (Scan, error) {
	var scan Scan
	if value := network.GetAnnotations()[annotationPrefix+site]; value != "" {
		if err := json.Unmarshal([]byte(value), &scan); err != nil {
			return Scan{}, err
		}
	}
	return scan, nil
}

// Store sets the latest operation for a site on the object to be updated with its resource version.
func Store(network metav1.Object, site string, scan Scan) {
	value, _ := json.Marshal(scan)
	annotations := map[string]string{}
	maps.Copy(annotations, network.GetAnnotations())
	annotations[annotationPrefix+site] = string(value)
	network.SetAnnotations(annotations)
}

// HubSite returns the site of an enrolled Hub with a tunnel.
func HubSite(hub *v1alpha1.NetworkEnrollment) string {
	status := hub.Status
	enrolledHub := status.Role == string(stationnetwork.RoleHub) && status.Phase == v1alpha1.NetworkEnrollmentEnrolled
	if !enrolledHub || status.TunnelAddress == "" {
		return ""
	}
	return status.Site
}

// HubResult is the result recorded by Station API for the given run.
func HubResult(hub metav1.Object, id string) (done, failed bool) {
	value := hub.GetAnnotations()[resultAnnotation]
	return value == id+":ok" || value == id+":failed", value == id+":failed"
}

// SetHubResult records on the Hub's enrollment how the given run ended.
func SetHubResult(hub *v1alpha1.NetworkEnrollment, id string, failed bool) {
	result := ":ok"
	if failed {
		result = ":failed"
	}
	metav1.SetMetaDataAnnotation(&hub.ObjectMeta, resultAnnotation, id+result)
}
