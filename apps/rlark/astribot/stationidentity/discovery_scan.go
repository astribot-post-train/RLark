package stationidentity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
)

const (
	// DiscoveryScanLifetime bounds the time Hubs have to return a scan.
	DiscoveryScanLifetime         = 5 * time.Minute
	discoveryScanPrefix           = "discovery-scan.station.rlark.io/"
	discoveryScanResultAnnotation = "station.rlark.io/discovery-scan-result"
)

// DiscoveryScan is the latest one-shot scan for a site. Its target Hub UIDs
// are captured at acceptance so a replacement enrollment cannot complete it.
type DiscoveryScan struct {
	ID        string      `json:"id"`
	StartedAt time.Time   `json:"startedAt"`
	Hubs      []types.UID `json:"hubs"`
}

// DiscoveryScanFor reads the site's latest operation from SiteNetwork metadata.
func DiscoveryScanFor(network *unstructured.Unstructured, site string) (DiscoveryScan, error) {
	var scan DiscoveryScan
	if value := network.GetAnnotations()[discoveryScanPrefix+site]; value != "" {
		if err := json.Unmarshal([]byte(value), &scan); err != nil {
			return DiscoveryScan{}, err
		}
	}
	return scan, nil
}

// StoreDiscoveryScan sets the latest operation for a site on the object to be
// updated with its resource version.
func StoreDiscoveryScan(network *unstructured.Unstructured, site string, scan DiscoveryScan) error {
	value, err := json.Marshal(scan)
	if err != nil {
		return err
	}
	setAnnotation(network, discoveryScanPrefix+site, string(value))
	return nil
}

// DiscoveryScanHubSite returns the site of an enrolled Hub with a tunnel.
func DiscoveryScanHubSite(hub *unstructured.Unstructured) string {
	status := typed[v1alpha1.NetworkEnrollment](hub.Object).Status
	if status.Role != "Hub" || status.Phase != v1alpha1.NetworkEnrollmentEnrolled || status.TunnelAddress == "" || hub.GetUID() == "" {
		return ""
	}
	return status.Site
}

// DiscoveryScanHubResult is the result recorded by Station API for the given run.
func DiscoveryScanHubResult(hub *unstructured.Unstructured, id string) (done, failed bool) {
	value := hub.GetAnnotations()[discoveryScanResultAnnotation]
	return value == id+":ok" || value == id+":failed", value == id+":failed"
}

// pendingScan is a scan a Hub has still to report on, for the discovery its site declares.
type pendingScan struct {
	DiscoveryScan
	hub       *unstructured.Unstructured
	discovery v1alpha1.SiteNetworkDiscovery
}

func (s *pendingScan) deadline() time.Time { return s.StartedAt.Add(DiscoveryScanLifetime) }

// pendingDiscoveryScan is the scan outstanding for the Hub enrolled with the key; nil when there is none.
func (d *NetworkDocuments) pendingDiscoveryScan(ctx context.Context, key string) (*pendingScan, error) {
	index, err := d.Enrolled.Lookup(ctx, key)
	if err != nil || index[key] == nil {
		return nil, err
	}
	indexed := index[key]
	hub, err := d.Client.Resource(NetworkEnrollmentGVR).Namespace(indexed.GetNamespace()).Get(ctx, indexed.GetName(), metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	site := DiscoveryScanHubSite(hub)
	if site == "" || hub.GetUID() != indexed.GetUID() || nestedString(hub, "status", "publicKey") != key {
		return nil, nil
	}
	network, err := ReadSiteNetwork(ctx, d.Client)
	if err != nil {
		return nil, err
	}
	discovery := siteDiscovery(typed[v1alpha1.SiteNetwork](network.Object), site)
	if !discovery.Enabled {
		return nil, nil
	}
	scan, err := DiscoveryScanFor(network, site)
	if err != nil || scan.ID == "" || !slices.Contains(scan.Hubs, hub.GetUID()) {
		return nil, err
	}
	pending := &pendingScan{scan, hub, discovery}
	if done, _ := DiscoveryScanHubResult(hub, scan.ID); done || !clock(d.Now).Before(pending.deadline()) {
		return nil, nil
	}
	return pending, nil
}

// ServeDiscoveryScan returns an outstanding scan only to a Hub that proves
// possession of the key of an enrollment targeted by that operation.
func (d *NetworkDocuments) ServeDiscoveryScan(w http.ResponseWriter, r *http.Request) {
	var request documentRequest
	if !decodeBody(w, r, &request) || !d.proven(w, request) {
		return
	}
	scan, err := d.pendingDiscoveryScan(r.Context(), request.PublicKey)
	if err != nil {
		unavailable(w, "discovery scan", err, "discovery scan storage unavailable")
		return
	}
	if scan == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ID       string    `json:"id"`
		Deadline time.Time `json:"deadline"`
	}{scan.ID, scan.deadline()})
}

var errDiscoveryHubChanged = errors.New("the discovery Hub enrollment changed")

// finishDiscoveryScan records on the enrollment of the scan's Hub, if it is still the one of the key, how the scan ended.
func (d *NetworkDocuments) finishDiscoveryScan(ctx context.Context, scan *pendingScan, key string, failed bool) error {
	hub := scan.hub
	enrollments := d.Client.Resource(NetworkEnrollmentGVR).Namespace(hub.GetNamespace())
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := enrollments.Get(ctx, hub.GetName(), metav1.GetOptions{})
		if err != nil {
			return err
		}
		sameHub := current.GetUID() == hub.GetUID() && DiscoveryScanHubSite(current) == DiscoveryScanHubSite(hub)
		if !sameHub || nestedString(current, "status", "publicKey") != key {
			return errDiscoveryHubChanged
		}
		if done, _ := DiscoveryScanHubResult(current, scan.ID); done {
			return nil
		}
		result := ":ok"
		if failed {
			result = ":failed"
		}
		setAnnotation(current, discoveryScanResultAnnotation, scan.ID+result)
		_, err = enrollments.Update(ctx, current, metav1.UpdateOptions{})
		return err
	})
}
