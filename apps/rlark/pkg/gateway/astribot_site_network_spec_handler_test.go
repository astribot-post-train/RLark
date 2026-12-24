package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

const siteNetworkSpecPath = "/api/v1/station/site-network/spec"

// What the GET answers, edited, goes back as it is: the lists given are replaced, numbers stay numbers, and what the
// caller did not give is not touched.
func TestUpdateSiteNetworkSpecReplacesTheListsGiven(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g, original := siteNetworkGateway()
	status, body := siteNetworkCall(t, g, g.handleGetSiteNetworkSpec, "GET", siteNetworkSpecPath, "", "admin")
	var read map[string]any
	if err := json.Unmarshal(body, &read); err != nil || status != 200 || read["resourceVersion"] != "7" || len(read["nodes"].([]any)) != 3 || len(read["sites"].([]any)) != 2 {
		t.Fatalf("GET status=%d err=%v body=%s", status, err, body)
	}
	updateSiteNetworkVersion(g)
	status, body = siteNetworkCall(t, g, g.handleUpdateSiteNetworkSpec, "PUT", siteNetworkSpecPath,
		`{"resourceVersion":"7","names":[{"name":"gateway.rlark.internal","address":"10.254.240.1"}],
		"nodes":[{"clusterID":"cluster-a","nodeName":"hub-c","role":"Hub","relay":true,"listenPort":51821}]}`, "admin")
	if status != 200 || !strings.Contains(string(body), `"resourceVersion":"8"`) || !strings.Contains(string(body), "hub-c") {
		t.Fatalf("PUT status=%d body=%s", status, body)
	}
	stored, err := g.stationClient.Resource(stationresource.SiteNetworkGVR).Namespace("station-system").Get(context.Background(), "default", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before, _, _ := unstructured.NestedMap(original.Object, "spec")
	after, _, _ := unstructured.NestedMap(stored.Object, "spec")
	if !reflect.DeepEqual(before["sites"], after["sites"]) || before["pool"] != after["pool"] {
		t.Errorf("what was not given changed: %#v", after)
	}
	if want := []any{map[string]any{"clusterID": "cluster-a", "nodeName": "hub-c", "role": "Hub", "relay": true, "listenPort": int64(51821)}}; !reflect.DeepEqual(after["nodes"], want) {
		t.Errorf("nodes: %#v", after["nodes"])
	}
}

func TestUpdateSiteNetworkSpecRefusals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	resource := schema.GroupResource{Group: "station.rlark.io", Resource: "sitenetworks"}
	for name, test := range map[string]struct {
		body, role string
		refusal    error
		status     int
		says       string
	}{
		"not an administrator":      {body: `{"resourceVersion":"7","names":[]}`, role: "user", status: 403},
		"no version":                {body: `{"names":[]}`, role: "admin", status: 400, says: "resourceVersion"},
		"nothing to change":         {body: `{"resourceVersion":"7"}`, role: "admin", status: 400, says: "nodes, names or sites"},
		"not a list":                {body: `{"resourceVersion":"7","names":{}}`, role: "admin", status: 400, says: "names must be a list"},
		"no list":                   {body: `{"resourceVersion":"7","names":null}`, role: "admin", status: 400, says: "names must be a list"},
		"another field":             {body: `{"resourceVersion":"7","pool":"10.0.0.0/24"}`, role: "admin", status: 400},
		"changed meanwhile":         {body: `{"resourceVersion":"6","names":[]}`, role: "admin", refusal: apierrors.NewConflict(resource, "default", errors.New("changed")), status: 409},
		"the schema refuses it":     {body: `{"resourceVersion":"7","sites":[]}`, role: "admin", refusal: apierrors.NewBadRequest("spec.sites: too few"), status: 400, says: "too few"},
		"the plane does not answer": {body: `{"resourceVersion":"7","names":[]}`, role: "admin", refusal: apierrors.NewServiceUnavailable("starting"), status: 503},
	} {
		t.Run(name, func(t *testing.T) {
			g, _ := siteNetworkGateway()
			g.stationClient.(*dynamicfake.FakeDynamicClient).PrependReactor("update", "sitenetworks", func(action k8stesting.Action) (bool, runtime.Object, error) {
				update := action.(k8stesting.UpdateActionImpl)
				if update.UpdateOptions.FieldValidation != metav1.FieldValidationStrict || !strings.Contains(test.body, update.GetObject().(*unstructured.Unstructured).GetResourceVersion()) {
					t.Errorf("written as %+v", update)
				}
				return true, nil, test.refusal
			})
			status, body := siteNetworkCall(t, g, g.handleUpdateSiteNetworkSpec, "PUT", siteNetworkSpecPath, test.body, test.role)
			if status != test.status || !strings.Contains(string(body), test.says) {
				t.Errorf("status=%d body=%s", status, body)
			}
		})
	}
}
