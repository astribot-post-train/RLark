package stations

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// ObservationRoutes is assembled by the Gateway after applying admin middleware.
type ObservationRoutes struct {
	StationClient         dynamic.Interface
	Clusters, Enrollments schema.GroupVersionResource
	ClusterNamespace      func(*gin.Context) (string, string, bool)
	ReadMember            MemberReader
	RespondError          ErrorResponder
	RespondKubeError      func(*gin.Context, string, error)
}

func (r ObservationRoutes) Register(admin *gin.RouterGroup) {
	admin.GET("/:name/running-images", r.runningImages)
}

type stationRunningImage struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	Image     string `json:"image"`
	ImageID   string `json:"imageID,omitempty"`
}

// runningImages returns an admin-only snapshot of observed container
// images from the member cluster that owns the selected station record.
func (r ObservationRoutes) runningImages(c *gin.Context) {
	name, uid := c.Param("name"), c.Query("node_uid")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	upstreamError := func(err error) {
		log.FromContext(ctx).Error(err, "Cannot read station running images", "cluster", c.Query("cluster_id"), "node", name)
		r.RespondError(c, http.StatusBadGateway, UpstreamUnavailable, "Running container images are unavailable")
	}
	agentID, ok := r.ResolveStation(c, name, uid, upstreamError)
	if !ok {
		return
	}
	// A Pod names its node without a UID: the Node is checked on both sides of the read, so that a name used again
	// meanwhile cannot mix two instances.
	if _, err := r.ReadMember.StationNode(ctx, agentID, name, uid); err != nil {
		r.Refuse(c, err, upstreamError)
		return
	}
	images, err := r.nodeImages(ctx, agentID, name)
	if err != nil {
		upstreamError(err)
		return
	}
	if _, err := r.ReadMember.StationNode(ctx, agentID, name, uid); err != nil {
		r.Refuse(c, err, upstreamError)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": images})
}

// nodeImages lists, page by page, the images of the running containers of the node's Pods that have not ended.
func (r ObservationRoutes) nodeImages(ctx context.Context, agentID, name string) ([]stationRunningImage, error) {
	query := url.Values{"fieldSelector": {fields.OneTermEqualSelector("spec.nodeName", name).String()}, "limit": {"200"}}
	images := []stationRunningImage{}
	for {
		var page corev1.PodList
		if _, err := r.ReadMember.readObject(ctx, agentID, "/api/v1/pods?"+query.Encode(), noReadLimit, &page); err != nil {
			return nil, err
		}
		for _, pod := range page.Items {
			images = append(images, runningContainers(&pod)...)
		}
		if page.Continue == "" {
			break
		}
		query.Set("continue", page.Continue)
	}
	slices.SortFunc(images, func(a, b stationRunningImage) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Pod, b.Pod), cmp.Compare(a.Container, b.Container))
	})
	return images, nil
}

// runningContainers are the images of the Pod's running containers; a Pod that ended has none.
func runningContainers(pod *corev1.Pod) []stationRunningImage {
	if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
		return nil
	}
	var images []stationRunningImage
	statuses := slices.Concat(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses)
	for _, status := range statuses {
		if status.State.Running != nil {
			images = append(images, stationRunningImage{pod.Namespace, pod.Name, status.Name, status.Image, status.ImageID})
		}
	}
	return images
}
