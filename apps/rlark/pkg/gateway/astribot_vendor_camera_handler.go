package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// vendorCameraURL is where an S1U's Orin, at its address on the site's own network, takes a WebRTC offer.
var vendorCameraURL = func(entry string) string { return "http://" + entry + ":5100/offer" }

// handleVendorCameraOffer answers POST /api/v1/vendor-pages/{address}/offer: the WebRTC offer of the vendor page of
// the robot at this tunnel address, passed on to the robot's Orin. The vendor's script posts it to 192.168.0.11, which
// only the robot's own network has. The media then goes between the browser and the Orin directly, so the viewer is on
// the Orin's network.
func (g *Gateway) handleVendorCameraOffer(c *gin.Context) {
	ctx := c.Request.Context()
	robot, err := g.robotAtAddress(ctx, c.Param("address"))
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Node request failed")
		return
	}
	if robot == nil {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "no robot has this address")
		return
	}
	if !g.authorizeTenantObjectByName(c, "nodes", robot.Namespace, robot.Name) {
		return
	}
	machine, refused := g.joinedMachine(ctx, robot.Name, robot.Namespace)
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	if machine == nil || machine.Status.Entry.Address == "" {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "RLark does not know this robot's Orin")
		return
	}
	entry := machine.Status.Entry.Address
	offer := http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, vendorCameraURL(entry), offer)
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

// robotAtAddress is the S1U's Node with this tunnel address, nil when there is none.
func (g *Gateway) robotAtAddress(ctx context.Context, address string) (*rlarkv1alpha1.Node, error) {
	nodes, err := g.kubeClient.RlinfV1alpha1().Nodes("").List(ctx, metav1.ListOptions{LabelSelector: stationv1alpha1.RobotModelLabel + "=s1u"})
	if err != nil {
		return nil, err
	}
	var robot *rlarkv1alpha1.Node
	for i := range nodes.Items {
		if slices.Contains(nodes.Items[i].Status.Addresses, corev1.NodeAddress{Type: corev1.NodeInternalIP, Address: address}) {
			robot = &nodes.Items[i]
		}
	}
	return robot, nil
}
