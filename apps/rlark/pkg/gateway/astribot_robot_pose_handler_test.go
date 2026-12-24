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
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A home pose moves the robot whenever it is idle later, so it is declared only on a robot RLark drives, and who
// declared it stays on the Node; clearing it is always allowed.
func TestAHomePoseIsDeclaredOnlyOnARobotRLarkDrives(t *testing.T) {
	gin.SetMode(gin.TestMode)
	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: "s1u-01-x86", Namespace: "robots", ResourceVersion: "7",
		Labels:      map[string]string{"rlark.io/robot-id": "s1u_01", stationv1alpha1.RobotHolderLabel: stationv1alpha1.RobotHeldVendor, stationv1alpha1.RobotPowerStateLabel: "ready"},
		Annotations: map[string]string{},
	}}
	g := &Gateway{accessors: map[string]*resourceAccessor{"nodes": {
		get: func(context.Context, string, string, metav1.GetOptions) (any, error) { return node, nil },
		patch: func(_ context.Context, _, _ string, data []byte) (any, error) {
			var patch struct {
				Metadata struct{ Labels, Annotations map[string]*string }
			}
			if err := json.Unmarshal(data, &patch); err != nil {
				t.Fatal(err)
			}
			for key, value := range patch.Metadata.Labels {
				if value == nil {
					delete(node.Labels, key)
				} else {
					node.Labels[key] = *value
				}
			}
			for key, value := range patch.Metadata.Annotations {
				node.Annotations[key] = *value
			}
			return node, nil
		},
	}}}
	serveNodes(g)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(authRoleKey, roleAdmin)
		c.Set(authSubjectKey, "operator")
		c.Next()
	})
	g.registerRobotRoutes(router.Group("/nodes"))
	pose := func(desired string) int {
		response := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/nodes/s1u-01-x86/robot-pose?namespace=robots", strings.NewReader(`{"desired":"`+desired+`"}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(response, req)
		return response.Code
	}
	if code := pose("home"); code != http.StatusConflict || node.Labels[stations.RobotPoseLabel] != "" {
		t.Fatalf("a vendor-held robot took a home pose: %d %+v", code, node.Labels)
	}
	node.Labels[stationv1alpha1.RobotHolderLabel] = stationv1alpha1.RobotHeldRLark
	if code := pose("home"); code != http.StatusOK || !strings.HasPrefix(node.Labels[stations.RobotPoseLabel], "home.") {
		t.Fatalf("set home: %d %+v", code, node.Labels)
	}
	var record struct{ Desired, By, At string }
	if err := json.Unmarshal([]byte(node.Annotations[stations.RobotPoseLabel+"-set"]), &record); err != nil || !strings.HasPrefix(record.Desired, "home.") || record.By != "operator" || record.At == "" {
		t.Fatalf("who set the pose: %q %v", node.Annotations[stations.RobotPoseLabel+"-set"], err)
	}
	node.Labels[stationv1alpha1.RobotHolderLabel] = stationv1alpha1.RobotHeldVendor
	if code := pose(""); code != http.StatusOK || node.Labels[stations.RobotPoseLabel] != "" {
		t.Fatalf("clear on a vendor-held robot: %d %+v", code, node.Labels)
	}
}
