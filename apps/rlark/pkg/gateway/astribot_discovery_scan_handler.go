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

func (g *Gateway) handleDiscoveryScan(c *gin.Context) {
	site := c.Param("site")
	if len(validation.IsDNS1123Label(site)) != 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "site must be a DNS label")
		return
	}
	start := c.Request.Method == http.MethodPost
	var request struct {
		ID string `json:"id"`
	}
	if start {
		if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
			return
		}
		if id, err := uuid.Parse(request.ID); err != nil || id.Version() != 4 || id.String() != request.ID {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "id must be a canonical version-4 UUID")
			return
		}
	}
	ctx := c.Request.Context()
	result, created, err := g.discoveryScan(ctx, site, request.ID)
	if refused, ok := err.(*refusal); ok {
		respondRefusal(c, refused)
		return
	}
	if err != nil {
		respondKubeError(c, "Site discovery scan request failed", err)
		return
	}
	if created {
		log.FromContext(ctx).WithName("audit").Info("site discovery scan started", "actor", c.GetString(authSubjectKey), "site", site, "scan", result.ID)
	}
	status := http.StatusOK
	if start && result != nil && result.Phase == "Running" {
		status = http.StatusAccepted
	}
	c.JSON(status, result)
}

// discoveryScan is the site's current scan; with startID it starts one under that ID unless one is running or has
// it. It is nil when the site has none and none was started; created says this call started it.
func (g *Gateway) discoveryScan(ctx context.Context, site, startID string) (result *discoveryScanView, created bool, err error) {
	start := startID != ""
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		rawNetwork, err := g.siteNetwork(ctx)
		if err != nil {
			return err
		}
		network, err := fromUnstructured[stationv1alpha1.SiteNetwork](rawNetwork)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(network.Spec.Sites, func(entry stationv1alpha1.SiteNetworkSite) bool { return entry.Name == site })
		if index < 0 {
			return &refusal{http.StatusNotFound, CodeResourceNotFound, "site not found"}
		}
		scan, err := stationidentity.DiscoveryScanFor(rawNetwork, site)
		if err != nil || scan.ID == "" && !start {
			return err
		}
		hubs, err := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if scan.ID != "" {
			current := discoveryScanStatus(scan, hubs.Items, now)
			if !start || current.Phase == "Running" || scan.ID == startID {
				result = &current
				return nil
			}
		}
		scan, err = newDiscoveryScan(&network, network.Spec.Sites[index], hubs.Items, startID, now)
		if err != nil {
			return err
		}
		if err := stationidentity.StoreDiscoveryScan(rawNetwork, site, scan); err != nil {
			return err
		}
		if _, err := g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(rawNetwork.GetNamespace()).Update(ctx, rawNetwork, metav1.UpdateOptions{}); err != nil {
			return err
		}
		created = true
		current := discoveryScanStatus(scan, hubs.Items, now)
		result = &current
		return nil
	})
	return result, created, err
}

// newDiscoveryScan is a scan of the site by its enrolled Hubs, refused until the site's saved settings are applied.
func newDiscoveryScan(network *stationv1alpha1.SiteNetwork, site stationv1alpha1.SiteNetworkSite, hubs []unstructured.Unstructured, id string, now time.Time) (stationidentity.DiscoveryScan, error) {
	scan := stationidentity.DiscoveryScan{ID: id, StartedAt: now, Hubs: discoveryScanHubs(hubs, site.Name)}
	switch {
	case site.Discovery == nil || !site.Discovery.Enabled:
		return scan, &refusal{http.StatusConflict, CodeResourceConflict, "save discovery settings for this site before scanning"}
	case network.Status.ObservedGeneration < network.Generation:
		return scan, &refusal{http.StatusConflict, CodeResourceConflict, "discovery settings are still being applied"}
	case len(scan.Hubs) == 0:
		return scan, &refusal{http.StatusConflict, CodeResourceConflict, "no enrolled Hub has received discovery settings for this site"}
	}
	return scan, nil
}
