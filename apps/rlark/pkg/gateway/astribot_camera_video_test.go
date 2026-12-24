package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func TestTheVideoRelayIsToldTheRobotsAddressAndNeverAPassingFailureAsARefusal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	resource := schema.GroupResource{Group: "rlinf.io", Resource: "nodes"}
	nodes := &resourceAccessor{get: func(_ context.Context, _, name string, _ metav1.GetOptions) (any, error) {
		node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
		switch name {
		case "s1u-03":
			node.Status.Addresses = []corev1.NodeAddress{
				{Type: corev1.NodeHostName, Address: "s1u-03"}, {Type: corev1.NodeInternalIP, Address: "10.254.240.103"}}
		case "gone":
			return nil, apierrors.NewNotFound(resource, name)
		case "forbidden":
			return nil, apierrors.NewForbidden(resource, name, errors.New("the Gateway's own identity"))
		case "unread":
			return nil, errors.New("connection refused")
		}
		return node, nil
	}}
	g := &Gateway{accessors: map[string]*resourceAccessor{"nodes": nodes}}
	router := gin.New()
	g.registerRobotRoutes(router.Group("/nodes"))
	for path, want := range map[string]struct {
		status int
		body   string
	}{
		"s1u-03/cameras/head/video":    {http.StatusOK, `{"source":"10.254.240.103"}`},
		"s1u-03/cameras/wall/video":    {http.StatusOK, `{"source":"10.254.240.103"}`},
		"s1u-03/cameras/stereo/video":  {http.StatusNotFound, "stereo"},
		"gone/cameras/head/video":      {http.StatusNotFound, "gone"},
		"joining/cameras/head/video":   {http.StatusServiceUnavailable, "no address"},
		"forbidden/cameras/head/video": {http.StatusServiceUnavailable, "cannot be read"},
		"unread/cameras/head/video":    {http.StatusServiceUnavailable, "connection refused"},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/nodes/"+path+"?namespace=rlark-robot&quality=small", nil))
		if response.Code != want.status || !strings.Contains(response.Body.String(), want.body) {
			t.Errorf("%s: %d %s, want %d %s", path, response.Code, response.Body, want.status, want.body)
		}
	}
	for _, route := range router.Routes() {
		if strings.Contains(route.Path, "whep") {
			t.Errorf("%s %s", route.Method, route.Path)
		}
	}
}
