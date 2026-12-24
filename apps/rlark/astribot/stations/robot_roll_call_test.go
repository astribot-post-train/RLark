package stations

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

func TestRollCallUsesManagedIdentityAndVerifiedMember(t *testing.T) {
	const id = "773576a1-5984-42d7-9db1-bad01837fd25"
	var events []string
	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: "r1", Namespace: apis.RLarkAgentNamespacePrefix + "a", Labels: map[string]string{
			stationv1alpha1.RobotHolderLabel: stationv1alpha1.RobotHeldRLark, stationv1alpha1.RobotPowerStateLabel: "ready", "rlark.io/robot-id": "S1U-336",
		},
	}}
	var memberFails bool
	routes := RobotRoutes{
		NodeStore: NodeStore{GetNode: func(_ context.Context, ns, name string) (*rlarkv1alpha1.Node, error) {
			if ns != node.Namespace || name != node.Name {
				t.Fatalf("unexpected target %s/%s", ns, name)
			}
			events = append(events, "node")
			return node, nil
		}},
		ValidateRobot: func(_ context.Context, found *rlarkv1alpha1.Node, uid string) error {
			if found != node || uid != "actual-uid" {
				t.Fatalf("unexpected management identity %s", uid)
			}
			events = append(events, "validate")
			return nil
		},
		ValidateMemberRobot: func(_ context.Context, namespace, name, uid string) error {
			if namespace != node.Namespace || name != node.Name || uid != "actual-uid" {
				t.Fatal("member identity changed")
			}
			events = append(events, "member")
			if memberFails {
				return apierrors.NewNotFound(rlarkv1alpha1.GroupVersion.WithResource("nodes").GroupResource(), name)
			}
			return nil
		},
		ForwardPose: func(_ context.Context, agent, name, actor string, body []byte) (*http.Response, error) {
			var payload struct {
				Action    string          `json:"action"`
				RobotID   string          `json:"robot_id"`
				RequestID string          `json:"request_id"`
				NodeUID   string          `json:"node_uid"`
				Before    json.RawMessage `json:"before"`
			}
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatal(err)
			}
			if agent != "a" || name != "r1" || actor != "operator" ||
				payload.RobotID != "S1U-336" || payload.RequestID != id || payload.NodeUID != "actual-uid" {
				t.Fatalf("unexpected dispatch %s %s %s %s", agent, name, actor, body)
			}
			events = append(events, payload.Action)
			if payload.Action == "roll_call_check" {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"before":3.25}`))}, nil
			}
			if string(payload.Before) != "3.25" {
				t.Fatalf("the device permit was not forwarded: %s", body)
			}
			return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(`{"phase":"homing","request_id":"` + id + `"}`))}, nil
		},
	}
	robot := robotRef{Namespace: node.Namespace, Name: "r1", NodeUID: "actual-uid"}
	start := rollCallRequest{Action: rollCallStart, RequestID: id, NodeUID: robot.NodeUID}
	got := routes.runRollCall(t.Context(), robotCaller{actor: "operator"}, robot, start)
	want := []string{"node", "validate", "member", "roll_call_check", "member", "roll_call"}
	if got.status != 202 || got.Phase != "homing" || got.RequestID != id || !reflect.DeepEqual(events, want) {
		t.Fatalf("answer %+v events %v", got, events)
	}
	events = nil
	got = routes.runRollCall(t.Context(), robotCaller{"operator", func(metav1.Object) bool { return false }}, robot, start)
	if got.status != 404 || !reflect.DeepEqual(events, []string{"node"}) {
		t.Fatalf("tenant denial %+v events %v", got, events)
	}
	events = nil
	memberFails = true
	got = routes.runRollCall(t.Context(), robotCaller{actor: "operator"}, robot, start)
	if got.status != 404 || !reflect.DeepEqual(events, []string{"node", "validate", "member"}) {
		t.Fatalf("stale member %+v events %v", got, events)
	}
}

func TestRollCallRequiresSingleUIDBoundTarget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	routes := RobotRoutes{
		TenantScope: func(*gin.Context) (func(metav1.Object) bool, bool) { return nil, true },
		Actor:       func(*gin.Context) string { return "operator" },
		RespondRefusal: func(c *gin.Context, refused *refuse.Refusal) {
			c.String(refused.Status, refused.Message)
		},
	}
	router := gin.New()
	routes.Register(router.Group("/robots"), func(*gin.Context) {})
	for _, body := range []string{
		`{"action":"roll_call","request_id":"773576a1-5984-42d7-9db1-bad01837fd25","robots":[{"namespace":"agent-a","name":"r1"}]}`,
		`{"action":"roll_call_stop","request_id":"bad","robots":[{"namespace":"agent-a","name":"r1","node_uid":"uid"}]}`,
		`{"action":"roll_call_status","robots":[]}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/robots/pose", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		reply := httptest.NewRecorder()
		router.ServeHTTP(reply, req)
		if reply.Code != http.StatusBadRequest {
			t.Fatalf("expected a bad request for %s: %d %s", body, reply.Code, reply.Body.String())
		}
	}
}
