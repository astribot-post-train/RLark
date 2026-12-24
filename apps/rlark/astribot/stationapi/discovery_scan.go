package stationapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"k8s.io/client-go/util/retry"
)

// pendingScan is a scan a Hub has still to report on, for the discovery its site declares.
type pendingScan struct {
	stationidentity.DiscoveryScan
	hub       *v1alpha1.NetworkEnrollment
	discovery v1alpha1.SiteNetworkDiscovery
}

func (s *pendingScan) deadline() time.Time {
	return s.StartedAt.Add(stationidentity.DiscoveryScanLifetime)
}

// pendingDiscoveryScan is the scan outstanding for the Hub enrolled with the key; nil when there is none.
func (d *NetworkDocuments) pendingDiscoveryScan(ctx context.Context, key string) (*pendingScan, error) {
	hub, err := d.enrollment(ctx, key)
	if hub == nil || err != nil {
		return nil, err
	}
	site := stationidentity.DiscoveryScanHubSite(hub)
	if site == "" || hub.Status.PublicKey != key {
		return nil, nil
	}
	network, err := stationidentity.ReadSiteNetwork(ctx, d.Client)
	if err != nil {
		return nil, err
	}
	discovery := siteDiscovery(network, site)
	if !discovery.Enabled {
		return nil, nil
	}
	scan, err := stationidentity.DiscoveryScanFor(network, site)
	if err != nil || scan.ID == "" || !slices.Contains(scan.Hubs, hub.UID) {
		return nil, err
	}
	pending := &pendingScan{scan, hub, discovery}
	if done, _ := stationidentity.DiscoveryScanHubResult(hub, scan.ID); done || !d.Now().Before(pending.deadline()) {
		return nil, nil
	}
	return pending, nil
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

// ServeDiscoveryScan returns an outstanding scan only to a Hub that proves the key of an enrollment the scan targets.
func (d *NetworkDocuments) ServeDiscoveryScan(w http.ResponseWriter, r *http.Request) {
	var request nodeapi.KeyProof
	if !decodeBody(w, r, &request) || !d.proven(w, r, request) {
		return
	}
	scan, err := d.pendingDiscoveryScan(r.Context(), request.PublicKey)
	if err != nil {
		unavailable(w, r, "discovery scan", err, "discovery scan storage unavailable")
		return
	}
	if scan == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	httpjson.Write(w, http.StatusOK, nodeapi.DiscoveryScan{ID: scan.ID, Deadline: scan.deadline()})
}

var errDiscoveryHubChanged = errors.New("the discovery Hub enrollment changed")

// finishDiscoveryScan records on the enrollment of the scan's Hub, if it is still the one of the key, how the scan ended.
func (d *NetworkDocuments) finishDiscoveryScan(ctx context.Context, scan *pendingScan, key string, failed bool) error {
	hub := scan.hub
	enrollments := d.Client.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(hub.Namespace)
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := typedobject.Get[v1alpha1.NetworkEnrollment](ctx, enrollments, hub.Name)
		if err != nil {
			return err
		}
		sameHub := current.UID == hub.UID && stationidentity.DiscoveryScanHubSite(&current) == stationidentity.DiscoveryScanHubSite(hub)
		if !sameHub || current.Status.PublicKey != key {
			return errDiscoveryHubChanged
		}
		if done, _ := stationidentity.DiscoveryScanHubResult(&current, scan.ID); done {
			return nil
		}
		stationidentity.SetDiscoveryScanHubResult(&current, scan.ID, failed)
		_, err = typedobject.Update(ctx, enrollments, &current)
		return err
	})
}
