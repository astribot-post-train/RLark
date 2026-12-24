package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/util/retry"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

type discoveryScanView struct {
	ID        string    `json:"id"`
	StartedAt time.Time `json:"startedAt"`
	Phase     string    `json:"phase"`
	Total     int       `json:"total"`
	Completed int       `json:"completed"`
	Failed    int       `json:"failed"`
}

func discoveryScanStatus(scan stationidentity.DiscoveryScan, hubs []unstructured.Unstructured, now time.Time) discoveryScanView {
	result := discoveryScanView{ID: scan.ID, StartedAt: scan.StartedAt, Phase: "Running", Total: len(scan.Hubs)}
	targets := make(map[types.UID]bool, len(scan.Hubs))
	for _, uid := range scan.Hubs {
		targets[uid] = true
	}
	for i := range hubs {
		hub := &hubs[i]
		if targets[hub.GetUID()] {
			done, failed := stationidentity.DiscoveryScanHubResult(hub, scan.ID)
			if done {
				result.Completed++
			}
			if failed {
				result.Failed++
			}
		}
	}
	if result.Completed == result.Total {
		result.Phase = "Succeeded"
		if result.Failed > 0 {
			result.Phase = "Failed"
		}
	} else if !now.Before(scan.StartedAt.Add(stationidentity.DiscoveryScanLifetime)) {
		result.Phase = "TimedOut"
	}
	return result
}

// discoveryScanHubs are the enrolled Hubs of the site that have received its discovery settings.
func discoveryScanHubs(hubs []unstructured.Unstructured, site string) []types.UID {
	var uids []types.UID
	for i := range hubs {
		record, err := fromUnstructured[stationv1alpha1.NetworkEnrollment](&hubs[i])
		var document struct {
			Discovery json.RawMessage `json:"discovery"`
		}
		if err == nil && stationidentity.DiscoveryScanHubSite(&hubs[i]) == site &&
			json.Unmarshal([]byte(record.Status.Config), &document) == nil &&
			len(document.Discovery) > 0 && string(document.Discovery) != "null" {
			uids = append(uids, record.UID)
		}
	}
	return uids
}

// handleGetDiscoveryScan answers GET /api/v1/station/site-network/sites/:site/scan: the site's last scan, null when it
// has none.
func (g *Gateway) handleGetDiscoveryScan(c *gin.Context) {
	site, ok := scannedSite(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	last, err := g.lastSiteScan(ctx, site)
	if err != nil {
		respondDiscoveryScanError(c, err)
		return
	}
	if last.scan.ID == "" {
		c.JSON(http.StatusOK, nil)
		return
	}
	hubs, err := g.enrolledNodes(ctx)
	if err != nil {
		respondDiscoveryScanError(c, err)
		return
	}
	c.JSON(http.StatusOK, discoveryScanStatus(last.scan, hubs, time.Now().UTC()))
}

// handleStartDiscoveryScan answers POST /api/v1/station/site-network/sites/:site/scan: it starts a scan under the
// request's ID, or answers with the one that is running or has the ID.
func (g *Gateway) handleStartDiscoveryScan(c *gin.Context) {
	site, ok := scannedSite(c)
	if !ok {
		return
	}
	var request struct {
		ID string `json:"id"`
	}
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	if id, err := uuid.Parse(request.ID); err != nil || id.Version() != 4 || id.String() != request.ID {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "id must be a canonical version-4 UUID")
		return
	}
	ctx := c.Request.Context()
	result, created, err := g.startDiscoveryScan(ctx, site, request.ID)
	if err != nil {
		respondDiscoveryScanError(c, err)
		return
	}
	if created {
		log.FromContext(ctx).WithName("audit").Info("site discovery scan started", "actor", c.GetString(authSubjectKey), "site", site, "scan", result.ID)
	}
	status := http.StatusOK
	if result.Phase == "Running" {
		status = http.StatusAccepted
	}
	c.JSON(status, result)
}

// scannedSite is the site the request names. On failure it has answered.
func scannedSite(c *gin.Context) (string, bool) {
	site := c.Param("site")
	if len(validation.IsDNS1123Label(site)) != 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "site must be a DNS label")
		return "", false
	}
	return site, true
}

func respondDiscoveryScanError(c *gin.Context, err error) {
	if refused, ok := err.(*refusal); ok {
		respondRefusal(c, refused)
		return
	}
	respondKubeError(c, "Site discovery scan request failed", err)
}

// siteScan is a site's last scan, without an ID when it has none, and the SiteNetwork it is stored on.
type siteScan struct {
	scan       stationidentity.DiscoveryScan
	rawNetwork *unstructured.Unstructured
	network    stationv1alpha1.SiteNetwork
	site       stationv1alpha1.SiteNetworkSite
}

func (g *Gateway) lastSiteScan(ctx context.Context, name string) (siteScan, error) {
	rawNetwork, err := g.siteNetwork(ctx)
	if err != nil {
		return siteScan{}, err
	}
	network, err := fromUnstructured[stationv1alpha1.SiteNetwork](rawNetwork)
	if err != nil {
		return siteScan{}, err
	}
	index := slices.IndexFunc(network.Spec.Sites, func(entry stationv1alpha1.SiteNetworkSite) bool { return entry.Name == name })
	if index < 0 {
		return siteScan{}, refuse(http.StatusNotFound, CodeResourceNotFound, "site not found")
	}
	scan, err := stationidentity.DiscoveryScanFor(rawNetwork, name)
	return siteScan{scan: scan, rawNetwork: rawNetwork, network: network, site: network.Spec.Sites[index]}, err
}

func (g *Gateway) enrolledNodes(ctx context.Context) ([]unstructured.Unstructured, error) {
	list, err := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// startDiscoveryScan starts a scan of the site under the ID unless one is running or has it; created says this call
// started it.
func (g *Gateway) startDiscoveryScan(ctx context.Context, site, id string) (result discoveryScanView, created bool, err error) {
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		last, err := g.lastSiteScan(ctx, site)
		if err != nil {
			return err
		}
		hubs, err := g.enrolledNodes(ctx)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if last.scan.ID != "" {
			result = discoveryScanStatus(last.scan, hubs, now)
			if result.Phase == "Running" || result.ID == id {
				return nil
			}
		}
		scan, err := newDiscoveryScan(last, hubs, id, now)
		if err != nil {
			return err
		}
		if err := stationidentity.StoreDiscoveryScan(last.rawNetwork, site, scan); err != nil {
			return err
		}
		if _, err := g.siteNetworks().Update(ctx, last.rawNetwork, metav1.UpdateOptions{}); err != nil {
			return err
		}
		result, created = discoveryScanStatus(scan, hubs, now), true
		return nil
	})
	return result, created, err
}

// newDiscoveryScan is a scan of the site by its enrolled Hubs, refused until the site's saved settings are applied.
func newDiscoveryScan(last siteScan, hubs []unstructured.Unstructured, id string, now time.Time) (stationidentity.DiscoveryScan, error) {
	site, network := last.site, last.network
	scan := stationidentity.DiscoveryScan{ID: id, StartedAt: now, Hubs: discoveryScanHubs(hubs, site.Name)}
	switch {
	case site.Discovery == nil || !site.Discovery.Enabled:
		return scan, refuseConflict("save discovery settings for this site before scanning")
	case network.Status.ObservedGeneration < network.Generation:
		return scan, refuseConflict("discovery settings are still being applied")
	case len(scan.Hubs) == 0:
		return scan, refuseConflict("no enrolled Hub has received discovery settings for this site")
	}
	return scan, nil
}
