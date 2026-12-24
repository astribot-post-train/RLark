package gateway

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func TestAVendorPagesCameraOfferGoesToTheRobotsOwnOrin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	orin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"asked":%q,"at":%q}`, body, r.Host+r.URL.Path)
	}))
	defer orin.Close()
	// Every address is the test server.
	network := &http.Transport{DialContext: func(ctx context.Context, protocol, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, protocol, orin.Listener.Addr().String())
	}}
	defer network.CloseIdleConnections()
	machine := handlerMachine("lab-01", "Joined", "", "")
	_ = unstructured.SetNestedField(machine.Object, "s1u-314", "status", "nodeName")
	_ = unstructured.SetNestedField(machine.Object, "cluster", "status", "clusterID")
	node := func(name, address string) *api.Node {
		return &api.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "agent", Labels: map[string]string{"rlark.io/robot-model": "s1u"}},
			Status: api.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: address}}}}
	}
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(node("s1u-314", "10.254.240.12"), node("s1u-999", "10.254.240.99")),
		astribotState: astribotState{stationClient: stationHandlerClient(stationHandlerCluster("cluster", "agent"), machine), vendorCameraClient: &http.Client{Transport: network}}}
	for address, want := range map[string]struct {
		status int
		body   string
	}{
		"10.254.240.12": {200, `{"asked":"offer","at":"192.168.31.56:5100/offer"}`},
		"10.254.240.99": {404, "Orin"},
		"192.168.60.1":  {404, "no robot"},
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/api/v1/vendor-pages/"+address+"/offer", strings.NewReader("offer"))
		c.Params = gin.Params{{Key: "address", Value: address}}
		c.Set(authRoleKey, "admin")
		g.handleVendorCameraOffer(c)
		if recorder.Code != want.status || !strings.Contains(recorder.Body.String(), want.body) {
			t.Fatalf("%s: %d %s", address, recorder.Code, recorder.Body.String())
		}
	}
}
