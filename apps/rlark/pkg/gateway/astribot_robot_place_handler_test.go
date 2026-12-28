package gateway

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
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

func TestARobotStandsAtOnePlaceAndAPlaceHasOneRobot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	nodes := map[string]*rlarkv1alpha1.Node{}
	for _, name := range []string{"s1u-314", "s1u-029"} {
		nodes[name] = &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "robots", Labels: map[string]string{"rlark.io/robot-id": name}}}
	}
	nodes["gpu-01"] = &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gpu-01", Namespace: "robots"}}
	g := &Gateway{accessors: map[string]*resourceAccessor{"nodes": {
		get: func(_ context.Context, _, name string, _ metav1.GetOptions) (any, error) { return nodes[name], nil },
		list: func(_ context.Context, _ string, options metav1.ListOptions) (any, error) {
			list := &rlarkv1alpha1.NodeList{}
			for _, node := range nodes {
				if stations.RobotPlaceLabel+"="+node.Labels[stations.RobotPlaceLabel] == options.LabelSelector {
					list.Items = append(list.Items, *node)
				}
			}
			return list, nil
		},
		patch: func(_ context.Context, _, name string, data []byte) (any, error) {
			var patch struct {
				Metadata struct{ Labels map[string]*string }
			}
			if err := json.Unmarshal(data, &patch); err != nil {
				return nil, err
			}
			if place := patch.Metadata.Labels[stations.RobotPlaceLabel]; place != nil {
				nodes[name].Labels[stations.RobotPlaceLabel] = *place
			} else {
				delete(nodes[name].Labels, stations.RobotPlaceLabel)
			}
			return nodes[name], nil
		},
	}}}
	serveNodes(g)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set(authRoleKey, roleAdmin) })
	g.registerRobotRoutes(router.Group("/nodes"))
	for _, step := range []struct {
		name, place string
		status      int
		now         string
	}{
		{"s1u-314", "2-3", 200, "2-3"},
		{"s1u-029", "2-3", 409, ""},
		{"s1u-314", "2-6", 400, "2-3"},
		{"s1u-314", "19-1", 400, "2-3"},
		{"s1u-314", "12-5", 200, "12-5"},
		{"s1u-029", "2-3", 200, "2-3"},
		{"s1u-029", "", 200, ""},
		{"gpu-01", "1-1", 400, ""},
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPut, "/nodes/"+step.name+"/robot-place?namespace=robots", strings.NewReader(`{"place":"`+step.place+`"}`))
		router.ServeHTTP(response, request)
		if now := nodes[step.name].Labels[stations.RobotPlaceLabel]; response.Code != step.status || now != step.now {
			t.Errorf("%+v: %d %s, at %q", step, response.Code, response.Body, now)
		}
	}
}
