package stations

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// ObservationRoutes is assembled by the Gateway after applying admin middleware.
type ObservationRoutes struct {
	StationClient         dynamic.Interface
	Clusters, Enrollments schema.GroupVersionResource
	ClusterNamespace      func(*gin.Context) (string, string, bool)
	ReadMember            MemberReader
	RespondError          func(*gin.Context, int, ErrorKind, string)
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
	if len(validation.IsDNS1123Subdomain(name)) > 0 || len(validation.IsDNS1123Subdomain(c.Query("cluster_id"))) > 0 || uid == "" {
		r.RespondError(c, http.StatusBadRequest, InvalidQuery, "valid node name, cluster_id and node_uid are required")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	clusterID := c.Query("cluster_id")
	upstreamError := func(err error) {
		log.FromContext(ctx).Error(err, "Cannot read station running images", "cluster", clusterID, "node", name)
		r.RespondError(c, http.StatusBadGateway, UpstreamUnavailable, "Running container images are unavailable")
	}
	agentID, ok := r.ResolveStation(c, name, uid, upstreamError)
	if !ok {
		return
	}

	// A Pod names its node without a UID. Check the member Node on both
	// sides of the read so name reuse during the snapshot cannot mix instances.
	verifyNode := func() bool {
		var node corev1.Node
		status, err := r.ReadMemberObject(ctx, agentID, "/api/v1/nodes/"+url.PathEscape(name), &node)
		switch {
		case status == http.StatusNotFound:
			r.RespondError(c, http.StatusNotFound, NotFound, "Node is absent from the member cluster")
		case err != nil:
			upstreamError(err)
		case node.Name != name || string(node.UID) != uid:
			r.RespondError(c, http.StatusConflict, Conflict, "Member node identity does not match the site node record")
		default:
			return true
		}
		return false
	}
	if !verifyNode() {
		return
	}
	images, err := r.nodeImages(ctx, agentID, name)
	if err != nil {
		upstreamError(err)
		return
	}
	if !verifyNode() {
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
		if _, err := r.ReadMemberObject(ctx, agentID, "/api/v1/pods?"+query.Encode(), &page); err != nil {
			return nil, err
		}
		for _, pod := range page.Items {
			if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
				continue
			}
			for _, status := range slices.Concat(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses) {
				if status.State.Running != nil {
					images = append(images, stationRunningImage{pod.Namespace, pod.Name, status.Name, status.Image, status.ImageID})
				}
			}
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

// ResolveStation verifies the management namespace and the enrollment for an observed node instance.
func (r ObservationRoutes) ResolveStation(c *gin.Context, name, uid string, upstreamError func(error)) (string, bool) {
	ctx := c.Request.Context()
	clusterID, namespace, ok := r.ClusterNamespace(c)
	if !ok {
		return "", false
	}
	agentID, prefixed := strings.CutPrefix(namespace, apis.RLarkAgentNamespacePrefix)
	if !prefixed || len(validation.IsDNS1123Label(agentID)) > 0 {
		r.RespondError(c, http.StatusConflict, Conflict, "Cluster namespace does not identify a Kubernetes agent")
		return "", false
	}

	clusters, err := listTyped[rlarkv1alpha1.Cluster](ctx, r.StationClient.Resource(r.Clusters))
	if err != nil {
		upstreamError(err)
		return "", false
	}
	if !ownsNamespaceAlone(clusters, clusterID, namespace) {
		r.RespondError(c, http.StatusConflict, Conflict, "Cluster namespace ownership could not be verified")
		return "", false
	}

	record, err := getTyped[stationv1alpha1.NetworkEnrollment](ctx, r.StationClient.Resource(r.Enrollments).Namespace(namespace), name)
	if err != nil {
		r.RespondKubeError(c, "Could not read site node record", err)
		return "", false
	}
	if record.Spec.Retired || record.Spec.NodeUID != uid || record.Spec.ClusterID != clusterID {
		r.RespondError(c, http.StatusConflict, Conflict, "Site node record no longer matches this node instance")
		return "", false
	}
	return agentID, true
}

// ownsNamespaceAlone says that the Cluster clusterID has the agent namespace, and no other Cluster claims it.
func ownsNamespaceAlone(clusters []rlarkv1alpha1.Cluster, clusterID, namespace string) bool {
	owned := false
	for _, cluster := range clusters {
		if cluster.Spec.AgentNamespace != namespace {
			continue
		}
		if cluster.Name != clusterID {
			return false
		}
		owned = true
	}
	return owned
}

// ReadMemberObject decodes the member's object or list at path; the status is 0 when no answer came.
func (r ObservationRoutes) ReadMemberObject(ctx context.Context, agentID, path string, object any) (int, error) {
	return r.ReadMember.readObject(ctx, agentID, path, noReadLimit, object)
}
