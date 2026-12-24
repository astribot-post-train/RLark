// Package discoveryscan starts the one-shot scans of the sites' networks an administrator asks for, and tells how the
// last one of a site went. The scan is kept on the SiteNetwork, and each Hub's result on the Hub's enrollment.
package discoveryscan

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/util/retry"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// Service has the SiteNetwork the scans are kept on and the NetworkEnrollments of every cluster.
type Service struct {
	SiteNetworks, Enrollments dynamic.ResourceInterface
}

// View is a scan as an administrator reads it.
type View struct {
	ID        string    `json:"id"`
	StartedAt time.Time `json:"startedAt"`
	Phase     string    `json:"phase"`
	Total     int       `json:"total"`
	Completed int       `json:"completed"`
	Failed    int       `json:"failed"`
}

func viewOf(scan stationidentity.DiscoveryScan, enrollments []stationv1alpha1.NetworkEnrollment, now time.Time) View {
	result := View{ID: scan.ID, StartedAt: scan.StartedAt, Phase: "Running", Total: len(scan.Hubs)}
	for i := range enrollments {
		if !slices.Contains(scan.Hubs, enrollments[i].UID) {
			continue
		}
		done, failed := stationidentity.DiscoveryScanHubResult(&enrollments[i], scan.ID)
		if done {
			result.Completed++
		}
		if failed {
			result.Failed++
		}
	}
	switch done := result.Completed == result.Total; {
	case done && result.Failed > 0:
		result.Phase = "Failed"
	case done:
		result.Phase = "Succeeded"
	case !now.Before(scan.StartedAt.Add(stationidentity.DiscoveryScanLifetime)):
		result.Phase = "TimedOut"
	}
	return result
}

// siteIn is the network's site of the name, in place.
func siteIn(network *stationv1alpha1.SiteNetwork, name string) (*stationv1alpha1.SiteNetworkSite, *refuse.Refusal) {
	index := slices.IndexFunc(network.Spec.Sites, func(site stationv1alpha1.SiteNetworkSite) bool { return site.Name == name })
	if index < 0 {
		return nil, refuse.New(http.StatusNotFound, "", "site not found")
	}
	return &network.Spec.Sites[index], nil
}

// siteScan is a site's last scan, without an ID when it has none, and the SiteNetwork it is stored on.
type siteScan struct {
	scan       stationidentity.DiscoveryScan
	rawNetwork *unstructured.Unstructured
	network    stationv1alpha1.SiteNetwork
	site       *stationv1alpha1.SiteNetworkSite
}

func (s Service) lastScan(ctx context.Context, name string) (last siteScan, err error) {
	if last.rawNetwork, err = s.SiteNetworks.Get(ctx, "default", metav1.GetOptions{}); err != nil {
		return last, err
	}
	if last.network, err = typedobject.Decode[stationv1alpha1.SiteNetwork](last.rawNetwork); err != nil {
		return last, err
	}
	site, refused := siteIn(&last.network, name)
	if refused != nil {
		return last, refused
	}
	last.site = site
	last.scan, err = stationidentity.DiscoveryScanFor(last.rawNetwork, name)
	return last, err
}

// Last is the site's last scan, nil when it has none.
func (s Service) Last(ctx context.Context, site string) (*View, error) {
	last, err := s.lastScan(ctx, site)
	if err != nil || last.scan.ID == "" {
		return nil, err
	}
	enrollments, err := typedobject.ListAll[stationv1alpha1.NetworkEnrollment](ctx, s.Enrollments)
	if err != nil {
		return nil, err
	}
	view := viewOf(last.scan, enrollments, time.Now().UTC())
	return &view, nil
}

// Start starts a scan of the site under the ID unless one is running or has it; created says this call started it.
func (s Service) Start(ctx context.Context, site, id string) (result View, created bool, err error) {
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		last, err := s.lastScan(ctx, site)
		if err != nil {
			return err
		}
		enrollments, err := typedobject.ListAll[stationv1alpha1.NetworkEnrollment](ctx, s.Enrollments)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if last.scan.ID != "" {
			result = viewOf(last.scan, enrollments, now)
			if result.Phase == "Running" || result.ID == id {
				return nil
			}
		}
		scan := stationidentity.DiscoveryScan{ID: id, StartedAt: now, Hubs: configuredHubs(enrollments, site)}
		if refused := startRefusal(last, scan); refused != nil {
			return refused
		}
		stationidentity.StoreDiscoveryScan(last.rawNetwork, site, scan)
		if _, err := s.SiteNetworks.Update(ctx, last.rawNetwork, metav1.UpdateOptions{}); err != nil {
			return err
		}
		result, created = viewOf(scan, enrollments, now), true
		return nil
	})
	return result, created, err
}

// configuredHubs are the enrolled Hubs of the site that have received its discovery settings.
func configuredHubs(enrollments []stationv1alpha1.NetworkEnrollment, site string) []types.UID {
	var uids []types.UID
	for i := range enrollments {
		var document struct {
			Discovery *json.RawMessage `json:"discovery"`
		}
		ofSite := stationidentity.DiscoveryScanHubSite(&enrollments[i]) == site
		if ofSite && json.Unmarshal([]byte(enrollments[i].Status.Config), &document) == nil && document.Discovery != nil {
			uids = append(uids, enrollments[i].UID)
		}
	}
	return uids
}

// startRefusal refuses a scan until the site's saved settings are applied and a Hub has them.
func startRefusal(last siteScan, scan stationidentity.DiscoveryScan) *refuse.Refusal {
	switch {
	case last.site.Discovery == nil || !last.site.Discovery.Enabled:
		return refuse.Conflict("save discovery settings for this site before scanning")
	case last.network.Status.ObservedGeneration < last.network.Generation:
		return refuse.Conflict("discovery settings are still being applied")
	case len(scan.Hubs) == 0:
		return refuse.Conflict("no enrolled Hub has received discovery settings for this site")
	}
	return nil
}
