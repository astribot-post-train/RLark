package gateway

import (
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

//go:embed astribot_s1u_capabilities.json
var s1uCapabilities json.RawMessage

var s1uBodyVariants = func() map[string]bool {
	var profile struct {
		Variants []struct{ ID string }
	}
	if err := json.Unmarshal(s1uCapabilities, &profile); err != nil {
		panic(err) // A bundled capability profile is a build-time invariant.
	}
	variants := make(map[string]bool, len(profile.Variants))
	for _, variant := range profile.Variants {
		variants[variant.ID] = true
	}
	return variants
}()

func stationModelCapabilities(model string) json.RawMessage {
	if model == "s1u" {
		return s1uCapabilities
	}
	return nil
}

type bodyStateSample struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	Age        *float64  `json:"ageSeconds,omitempty"`
	SourceAt   *float64  `json:"sourceUnixSeconds,omitempty"`
	Frame      string    `json:"frame,omitempty"`
	Position   []float64 `json:"position,omitempty"`
	Velocity   []float64 `json:"velocity,omitempty"`
	Quaternion []float64 `json:"quaternion,omitempty"`
}

type stationBodySnapshot struct {
	Version   int               `json:"version"`
	NodeUID   string            `json:"nodeUID"`
	Body      string            `json:"body"`
	Joints    []bodyStateSample `json:"joints"`
	Endpoints []bodyStateSample `json:"endpoints"`
}

func (g *Gateway) handleStationBodyState(c *gin.Context) {
	name, uid, clusterID := c.Param("name"), c.Query("node_uid"), c.Query("cluster_id")
	if len(validation.IsDNS1123Subdomain(name)) > 0 || len(validation.IsDNS1123Subdomain(clusterID)) > 0 || uid == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "valid node name, cluster_id and node_uid are required")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	observation := g.stationObservation()
	agentID, ok := observation.ResolveStation(c, name, uid, func(error) {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Could not verify cluster ownership")
	})
	if !ok {
		return
	}
	var node corev1.Node
	if status, err := observation.ReadMemberObject(ctx, agentID, "/api/v1/nodes/"+url.PathEscape(name), &node); err != nil {
		if status == http.StatusNotFound {
			respondError(c, http.StatusNotFound, CodeResourceNotFound, "Node is absent from the member cluster")
		} else {
			respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Member node is unavailable")
		}
		return
	}
	if string(node.UID) != uid {
		respondError(c, http.StatusConflict, CodeResourceConflict, "Member node identity does not match the site node record")
		return
	}
	model, body := node.Labels[stationv1alpha1.RobotModelLabel], node.Labels["rlark.io/robot-body"]
	capabilities := stationModelCapabilities(model)
	c.Header("Cache-Control", "no-store")
	if capabilities == nil || !s1uBodyVariants[body] {
		c.JSON(http.StatusOK, gin.H{"state": "unsupported"})
		return
	}

	snapshot, refused := g.readBodySnapshot(ctx, observation, agentID, name, uid, body)
	switch {
	case refused != nil:
		respondRefusal(c, refused)
	case snapshot == nil:
		c.JSON(http.StatusOK, gin.H{"state": "unavailable", "body": body, "capabilities": capabilities})
	default:
		c.JSON(http.StatusOK, gin.H{"state": "available", "body": body, "capabilities": capabilities, "snapshot": snapshot})
	}
}

const bodyObserverPods = "/api/v1/namespaces/" + stations.RobotAddonNamespace + "/pods"

// readBodySnapshot asks the robot's body observer for its state, nil when no observer runs there or it serves none.
func (g *Gateway) readBodySnapshot(
	ctx context.Context, observation stations.ObservationRoutes, agentID, name, uid, body string,
) (*stationBodySnapshot, *refusal) {
	pod, err := bodyObserverPod(ctx, observation, agentID, name)
	if err != nil {
		return nil, refuseUnavailable("Body observer is unavailable")
	}
	if pod == "" {
		return nil, nil
	}
	path := bodyObserverPods + "/" + url.PathEscape(pod) + ":" + stations.RobotCameraPort + "/proxy/body-state"
	response, err := g.proxyKubeRequest(ctx, http.MethodGet, agentID, path, nil)
	if err != nil {
		return nil, refuseUnavailable("Body observer is unavailable")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	var snapshot stationBodySnapshot
	read := response.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(response.Body, 32<<10)).Decode(&snapshot) == nil
	ofThisRobot := snapshot.NodeUID == uid && snapshot.Body == body
	if !read || snapshot.Version != 1 || !ofThisRobot {
		return nil, refuseUnavailable("Body observer returned an unavailable or mismatched snapshot")
	}
	return &snapshot, nil
}

// bodyObserverPod is the running pod on the node of the installed model Addon, the only source of body state; ""
// while the Addon or such a pod is absent.
func bodyObserverPod(ctx context.Context, observation stations.ObservationRoutes, agentID, name string) (string, error) {
	var addon appsv1.DaemonSet
	path := "/apis/apps/v1/namespaces/" + stations.RobotAddonNamespace + "/daemonsets/s1u-robot"
	status, err := observation.ReadMemberObject(ctx, agentID, path, &addon)
	if err != nil && status == http.StatusNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	query := url.Values{"labelSelector": {stations.RobotAddonSelector}, "fieldSelector": {"spec.nodeName=" + name}}
	var pods corev1.PodList
	if _, err := observation.ReadMemberObject(ctx, agentID, bodyObserverPods+"?"+query.Encode(), &pods); err != nil {
		return "", err
	}
	for _, pod := range pods.Items {
		running := pod.DeletionTimestamp == nil && pod.Status.Phase == corev1.PodRunning
		if running && metav1.IsControlledBy(&pod, &addon) {
			return pod.Name, nil
		}
	}
	return "", nil
}
