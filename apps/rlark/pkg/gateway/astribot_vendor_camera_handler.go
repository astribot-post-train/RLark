package gateway

import (
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// vendorCameraURL is where an S1U's Orin, at its address on the site's own network, takes a WebRTC offer.
var vendorCameraURL = func(entry string) string { return "http://" + entry + ":5100/offer" }

// handleVendorCameraOffer answers POST /api/v1/vendor-pages/{address}/offer: the WebRTC offer of the vendor page of
// the robot at this tunnel address, passed on to the robot's Orin. The vendor's script posts it to 192.168.0.11, which
// only the robot's own network has. The media then goes between the browser and the Orin directly, so the viewer is on
// the Orin's network.
func (g *Gateway) handleVendorCameraOffer(c *gin.Context) {
	ctx, address := c.Request.Context(), c.Param("address")
	nodes, err := g.kubeClient.RlinfV1alpha1().Nodes("").List(ctx, metav1.ListOptions{LabelSelector: "rlark.io/robot-model=s1u"})
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Node request failed")
		return
	}
	namespace, name := "", ""
	for _, node := range nodes.Items {
		for _, a := range node.Status.Addresses {
			if a.Type == corev1.NodeInternalIP && a.Address == address {
				namespace, name = node.Namespace, node.Name
			}
		}
	}
	if name == "" {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "no robot has this address")
		return
	}
	if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
		return
	}
	machines, err := g.stationClient.Resource(machineGVR).Namespace(machineNamespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Machine request failed")
		return
	}
	entry := ""
	for _, machine := range machines.Items {
		if node, _, _ := unstructured.NestedString(machine.Object, "status", "nodeName"); node != name {
			continue
		}
		cluster, _, _ := unstructured.NestedString(machine.Object, "status", "clusterID")
		agent, err := g.stationNamespace(c, cluster)
		if err != nil {
			return
		}
		if agent == namespace {
			entry, _, _ = unstructured.NestedString(machine.Object, "status", "entry", "address")
		}
	}
	if entry == "" {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "RLark does not know this robot's Orin")
		return
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, vendorCameraURL(entry), http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10))
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, err.Error())
		return
	}
	request.Header.Set("Content-Type", "application/json")
	answer, err := (&http.Client{Timeout: 15 * time.Second}).Do(request)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, fmt.Sprintf("the robot's Orin at %s: %v", entry, err))
		return
	}
	defer func() { _ = answer.Body.Close() }()
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Type", answer.Header.Get("Content-Type"))
	c.Status(answer.StatusCode)
	_, _ = io.Copy(c.Writer, answer.Body)
}
