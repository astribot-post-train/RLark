package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

// A Run's claim on the robot holds none of it back.
func TestMachineRestartBlocksOutstandingRequestAndRecoversAfterCompletion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const name, uid, oldRequest = "s1u-01-x86", "node-uid", "request-old"
	namespace := apis.RLarkAgentNamespacePrefix + "agent-a"
	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: namespace, ResourceVersion: "7",
		Labels: map[string]string{"rlark.io/robot-model": "s1u", "rlark.io/restart-request": oldRequest, "rlark.io/robot-claim": "run-1"},
	}, Status: rlarkv1alpha1.NodeStatus{KubernetesNodeUID: uid}}
	enrollment := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "NetworkEnrollment",
		"metadata": map[string]any{"name": name, "namespace": namespace},
		"spec":     map[string]any{"clusterID": "cluster-a", "nodeUID": uid},
	}}
	cluster := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "rlinf.io/v1alpha1", "kind": "Cluster",
		"metadata": map[string]any{"name": "cluster-a"},
		"spec":     map[string]any{"agentNamespace": namespace},
	}}
	stationClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		stationidentity.NetworkEnrollmentGVR: "NetworkEnrollmentList", stationidentity.RLarkClusterGVR: "ClusterList",
	}, enrollment, cluster)
	member := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, UID: uid}})
	}))
	defer member.Close()
	var patches int
	g := &Gateway{
		config: Config{ServerAddress: member.URL}, serverTransport: http.DefaultTransport.(*http.Transport),
		astribotState: astribotState{stationClient: stationClient},
		accessors: map[string]*resourceAccessor{"nodes": {
			get: func(context.Context, string, string, metav1.GetOptions) (any, error) { return node, nil },
			patch: func(_ context.Context, _, _ string, body []byte) (any, error) {
				patches++
				var patch struct {
					Metadata struct {
						ResourceVersion string            `json:"resourceVersion"`
						Labels          map[string]string `json:"labels"`
					} `json:"metadata"`
				}
				if err := json.Unmarshal(body, &patch); err != nil {
					t.Fatal(err)
				}
				if patch.Metadata.ResourceVersion != "7" || patch.Metadata.Labels["rlark.io/restart-request"] != "request-new" {
					t.Fatalf("unexpected restart patch: %s", body)
				}
				node.Labels["rlark.io/restart-request"] = "request-new"
				return node, nil
			},
		}},
	}
	serveNodes(g)
	router := gin.New()
	role := roleOperator
	router.Use(func(c *gin.Context) { c.Set(authRoleKey, role); c.Next() })
	router.POST("/nodes/:name/machine-restart", requireAdmin(), g.handleMachineRestart)
	post := func() *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		body := `{"request_id":"request-new","node_uid":"node-uid","resource_version":"7"}`
		req := httptest.NewRequest(http.MethodPost, "/nodes/"+name+"/machine-restart?namespace="+namespace, strings.NewReader(body))
		router.ServeHTTP(recorder, req)
		return recorder
	}
	if response := post(); response.Code != http.StatusForbidden || patches != 0 {
		t.Fatalf("non-admin submitted a machine restart: status=%d patches=%d body=%s", response.Code, patches, response.Body)
	}
	role = roleAdmin
	if response := post(); response.Code != http.StatusConflict || patches != 0 {
		t.Fatalf("outstanding restart was not fenced: status=%d patches=%d body=%s", response.Code, patches, response.Body)
	}
	// Only the tuner's record ends a request: the robot may still carry out one that a report calls refused.
	node.Annotations = map[string]string{"rlark.io/node-profile-report": "restart request request-old refused, the node profile does not hold; "}
	if response := post(); response.Code != http.StatusConflict || patches != 0 {
		t.Fatalf("a request without a final record was replaced: status=%d patches=%d body=%s", response.Code, patches, response.Body)
	}
	for i, record := range []string{`{"profile":"request-old","done":"2026-12-08T00:00:00Z"}`, `{"profile":"request-old","failed":"refused"}`} {
		node.Labels["rlark.io/restart-request"] = oldRequest
		node.Annotations = map[string]string{"rlark.io/restart-request-state": record}
		if response := post(); response.Code != http.StatusAccepted || patches != i+1 {
			t.Fatalf("%s did not release the next request: status=%d patches=%d body=%s", record, response.Code, patches, response.Body)
		}
	}
}
