package stations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

func TestCallSwitchesAreWrittenAndTakenAway(t *testing.T) {
	gin.SetMode(gin.TestMode)
	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "r1", Namespace: "agent-a",
		Labels: map[string]string{RobotIDLabel: "7", RobotCallMuteLabel: "true"}}}
	var written struct {
		Metadata struct{ Labels, Annotations map[string]any }
	}
	routes := ControlRoutes{
		NodeStore: NodeStore{
			GetNode: func(context.Context, string, string) (*rlarkv1alpha1.Node, error) { return node, nil },
			PatchNode: func(_ context.Context, _, _ string, patch []byte) (*rlarkv1alpha1.Node, error) {
				return node, json.Unmarshal(patch, &written)
			},
		},
		AuthorizeNode: func(*gin.Context, string, string) bool { return true },
		Actor:         func(*gin.Context) string { return "operator" },
		RespondFailure: func(c *gin.Context, message string, err error) {
			c.String(err.(*refuse.Refusal).Status, message)
		},
	}
	router := gin.New()
	routes.Register(router.Group("/nodes"), func(*gin.Context) {})
	put := func(route, body string) *httptest.ResponseRecorder {
		reply := httptest.NewRecorder()
		router.ServeHTTP(reply, httptest.NewRequest(http.MethodPut, "/nodes/r1/"+route, strings.NewReader(body)))
		return reply
	}
	if reply := put("robot-call", `{"active":true}`); reply.Code != http.StatusOK || written.Metadata.Annotations[RobotCallAnnotation] != "true" {
		t.Fatalf("call on: %d, %+v", reply.Code, written)
	}
	reply := put("robot-call-mute", `{"muted":false}`)
	if value, named := written.Metadata.Labels[RobotCallMuteLabel]; reply.Code != http.StatusOK || !named || value != nil {
		t.Fatalf("mute off: %d, %+v", reply.Code, written)
	}
	for _, body := range []string{``, `null`, `{}`, `{"active":null}`, `{"active":"true"}`, `{"muted":true}`} {
		if reply := put("robot-call", body); reply.Code != http.StatusBadRequest || reply.Body.String() != "active must be true or false" {
			t.Errorf("%s: %d %s", body, reply.Code, reply.Body)
		}
	}
}
