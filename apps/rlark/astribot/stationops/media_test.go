package stationops

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

func TestCamerasAreReadThroughTheAddonsOwnPod(t *testing.T) {
	const camera = "/api/v1/namespaces/rlark-system/pods/s1u-robot-new:18891/proxy/cameras"
	addon := `{"metadata":{"name":"s1u-robot","uid":"addon"}}`
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nodes/robot":
			_, _ = io.WriteString(w, `{"metadata":{"name":"robot","uid":"robot-uid","labels":{"rlark.io/robot-model":"s1u"}}}`)
		case "/apis/apps/v1/namespaces/rlark-system/daemonsets/s1u-robot":
			if addon == "" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, addon)
		case "/api/v1/namespaces/rlark-system/pods":
			query := r.URL.Query()
			if query.Get("labelSelector") != stations.RobotAddonSelector || query.Get("fieldSelector") != "spec.nodeName=robot" {
				t.Errorf("Pods asked for with %s", r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, `{"items":[
				{"metadata":{"name":"foreign","ownerReferences":[{"uid":"other","controller":true}]},"status":{"phase":"Running"}},
				{"metadata":{"name":"s1u-robot-new","ownerReferences":[{"uid":"addon","controller":true}]},"status":{"phase":"Running"}}]}`)
		case camera:
			_, _ = io.WriteString(w, `{"cameras":{}}`)
		default:
			t.Errorf("asked for %s", r.URL)
		}
	}))
	defer api.Close()
	client, err := kubernetes.NewForConfig(&rest.Config{Host: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	readsOf(t, partlyHungMembers{client}, "live").Register(mux)
	read := func() *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest("GET", nodesPath+"/robot/cameras?namespace=agent-live&node_uid=robot-uid", nil))
		return response
	}
	if response := read(); response.Code != http.StatusOK || response.Body.String() != `{"cameras":{}}` {
		t.Fatalf("cameras: HTTP %d %s", response.Code, response.Body)
	}
	for _, addon = range []string{"", `{"metadata":{"name":"s1u-robot","uid":"reinstalled"}}`} {
		if response := read(); response.Code != http.StatusServiceUnavailable {
			t.Errorf("without a Pod of the add-on %q: HTTP %d", addon, response.Code)
		}
	}
}
