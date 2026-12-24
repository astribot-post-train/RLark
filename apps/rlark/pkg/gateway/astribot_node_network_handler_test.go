package gateway

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clienttesting "k8s.io/client-go/testing"
)

type networkClientStub struct {
	calls int
	err   error
}

func (s *networkClientStub) Read(context.Context, string, string) (stationidentity.NodeNetworkSummary, error) {
	s.calls++
	return stationidentity.NodeNetworkSummary{State: "current", Interface: "st-wg0", Addresses: []string{"10.254.240.1/32"}}, s.err
}

func TestNodeNetworkAuthorizationAndFailures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name                                  string
		delisted, admin, missingNode, failure bool
		status, calls                         int
	}{
		{"visible", false, false, false, false, 200, 1},
		{"delisted user", true, false, false, false, 404, 0},
		{"delisted admin", true, true, false, false, 200, 1},
		{"node absent", false, false, true, false, 404, 0},
		{"station unavailable", false, false, false, true, 503, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster := &api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}, Spec: api.ClusterSpec{AgentNamespace: "agent", Delisted: tc.delisted}}
			node := &api.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "agent"}}
			client := clientset.NewSimpleClientset()
			if !tc.missingNode {
				_, err := client.RlinfV1alpha1().Nodes("agent").Create(context.Background(), node, metav1.CreateOptions{})
				if err != nil {
					t.Fatal(err)
				}
			}
			objects := stationHandlerClient(asUnstructured(t, cluster))
			stub := &networkClientStub{}
			if tc.failure {
				stub.err = errors.New("down")
			}
			g := &Gateway{kubeClient: client, accessors: registerAccessors(client), astribotState: astribotState{stationClient: objects, networkSummary: stub}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("GET", "/api/v1/node-networks/node?cluster_id=cluster", nil)
			c.Params = gin.Params{{Key: "name", Value: "node"}}
			if tc.admin {
				c.Set(authRoleKey, "admin")
			}
			g.handleNodeNetwork(c)
			if recorder.Code != tc.status || stub.calls != tc.calls {
				t.Fatalf("status=%d calls=%d body=%s", recorder.Code, stub.calls, recorder.Body.String())
			}
		})
	}
}

// A management API that does not answer says nothing of whether the cluster or the node exists.
func TestNodeNetworkTellsAnUnreadableNodeFromAMissingOne(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, resource := range []string{"clusters", "nodes"} {
		down := func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewServiceUnavailable("down")
		}
		client, objects := clientset.NewSimpleClientset(), stationHandlerClient(stationHandlerCluster("cluster", "agent"))
		client.PrependReactor("get", resource, down)
		objects.PrependReactor("get", resource, down)
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("GET", "/api/v1/node-networks/node?cluster_id=cluster", nil)
		c.Params = gin.Params{{Key: "name", Value: "node"}}
		(&Gateway{kubeClient: client, accessors: registerAccessors(client), astribotState: astribotState{stationClient: objects}}).handleNodeNetwork(c)
		if recorder.Code != 503 {
			t.Fatalf("%s unreadable: %d %s", resource, recorder.Code, recorder.Body.String())
		}
	}
}

func TestTheNetworkOfAHeldRobotIsItsRecords(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(&api.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "agent", UID: "held", Labels: map[string]string{"rlark.io/robot-holder": "vendor"}}})
	record := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NetworkEnrollment", "metadata": map[string]interface{}{"name": "node", "namespace": "agent"},
		"spec": map[string]interface{}{"nodeUID": "held"}, "status": map[string]interface{}{"observation": map[string]interface{}{"nodeUID": "held", "reportedAt": time.Now().UTC().Format(time.RFC3339),
			"wireguard": map[string]interface{}{"interface": "st-wg0", "addresses": []interface{}{"10.254.240.12/32"}}}}}}
	stub := &networkClientStub{}
	g := &Gateway{kubeClient: client, accessors: registerAccessors(client), astribotState: astribotState{stationClient: stationHandlerClient(stationHandlerCluster("cluster", "agent"), record), networkSummary: stub}}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("GET", "/api/v1/node-networks/node?cluster_id=cluster", nil)
	c.Params = gin.Params{{Key: "name", Value: "node"}}
	g.handleNodeNetwork(c)
	if recorder.Code != 200 || stub.calls != 0 || !strings.Contains(recorder.Body.String(), `"state":"current"`) || !strings.Contains(recorder.Body.String(), "10.254.240.12/32") {
		t.Fatalf("%d %s, %d calls to Station API", recorder.Code, recorder.Body.String(), stub.calls)
	}
}
