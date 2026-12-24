package stationidentity

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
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

func (d *NetworkDocuments) pendingDiscoveryScan(ctx context.Context, key string) (DiscoveryScan, *unstructured.Unstructured, error) {
	index, err := d.Enrolled.Lookup(ctx, key)
	if err != nil || index[key] == nil {
		return DiscoveryScan{}, nil, err
	}
	indexed := index[key]
	hub, err := d.Client.Resource(NetworkEnrollmentGVR).Namespace(indexed.GetNamespace()).Get(ctx, indexed.GetName(), metav1.GetOptions{})
	if err != nil {
		return DiscoveryScan{}, nil, err
	}
	site := DiscoveryScanHubSite(hub)
	if site == "" || hub.GetUID() != indexed.GetUID() || nestedString(hub, "status", "publicKey") != key {
		return DiscoveryScan{}, nil, nil
	}
	network, err := ReadSiteNetwork(ctx, d.Client)
	if err != nil {
		return DiscoveryScan{}, nil, err
	}
	if !siteDiscovery(typed[v1alpha1.SiteNetwork](network.Object), site).Enabled {
		return DiscoveryScan{}, nil, nil
	}
	scan, err := DiscoveryScanFor(network, site)
	done, _ := DiscoveryScanHubResult(hub, scan.ID)
	if err != nil || scan.ID == "" || done || !slices.Contains(scan.Hubs, hub.GetUID()) || !clock(d.Now).Before(scan.StartedAt.Add(DiscoveryScanLifetime)) {
		return DiscoveryScan{}, nil, err
	}
	return scan, hub, nil
}

// ServeDiscoveryScan returns an outstanding scan only to a Hub that proves
// possession of the key of an enrollment targeted by that operation.
func (d *NetworkDocuments) ServeDiscoveryScan(w http.ResponseWriter, r *http.Request) {
	var request nodeapi.KeyProof
	if !decodeBody(w, r, &request) || !d.proven(w, request) {
		return
	}
	scan, _, err := d.pendingDiscoveryScan(r.Context(), request.PublicKey)
	if err != nil {
		log.Printf("discovery scan: %v", err)
		writeError(w, http.StatusServiceUnavailable, "discovery scan storage unavailable")
		return
	}
	if scan.ID == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, nodeapi.DiscoveryScan{ID: scan.ID, Deadline: scan.StartedAt.Add(DiscoveryScanLifetime)})
}

var errDiscoveryHubChanged = errors.New("the discovery Hub enrollment changed")

func (d *NetworkDocuments) finishDiscoveryScan(ctx context.Context, hub *unstructured.Unstructured, key, id string, failed bool) error {
	enrollments := d.Client.Resource(NetworkEnrollmentGVR).Namespace(hub.GetNamespace())
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := enrollments.Get(ctx, hub.GetName(), metav1.GetOptions{})
		if err != nil {
			return err
		}
		if current.GetUID() != hub.GetUID() || nestedString(current, "status", "publicKey") != key || DiscoveryScanHubSite(current) != DiscoveryScanHubSite(hub) {
			return errDiscoveryHubChanged
		}
		if done, _ := DiscoveryScanHubResult(current, id); done {
			return nil
		}
		result := ":ok"
		if failed {
			result = ":failed"
		}
		setAnnotation(current, discoveryScanResultAnnotation, id+result)
		_, err = enrollments.Update(ctx, current, metav1.UpdateOptions{})
		return err
	})
}
