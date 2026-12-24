package gateway

import (
	"encoding/json"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

func TestTheNamingOfAClassIsReplacedAndTheRestStays(t *testing.T) {
	gin.SetMode(gin.TestMode)
	class := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeClass", "metadata": map[string]interface{}{"name": "s1u"},
		"spec": map[string]interface{}{"naming": map[string]interface{}{"nodeName": "s1u-%02d-x86", "labels": map[string]interface{}{"old": "%d"}}, "addons": []interface{}{"s1u-robot"}},
	}}
	g := &Gateway{astribotState: astribotState{stationClient: dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{stationresource.NodeClassGVR: "NodeClassList"}, class)}}
	const path = "/api/v1/station/node-classes/s1u/naming"
	status, body := nodeAdmissionCall(t, g.handleSetNodeClassNaming, "PUT", path, "s1u", `{"nodeName":"s1u-%03d","bodySerial":{"file":"/etc/robot.yaml","key":"serial_number"}}`)
	var naming map[string]interface{}
	_ = json.Unmarshal(body, &naming)
	if status != 200 || naming["nodeName"] != "s1u-%03d" || naming["labels"] != nil || naming["bodySerial"] == nil {
		t.Fatalf("set: %d %s", status, body)
	}
	stored, err := g.stationClient.Resource(stationresource.NodeClassGVR).Get(t.Context(), "s1u", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if addons, _, _ := unstructured.NestedStringSlice(stored.Object, "spec", "addons"); len(addons) != 1 {
		t.Fatalf("the rest of the class: %v", stored.Object["spec"])
	}
	if status, _ := nodeAdmissionCall(t, g.handleSetNodeClassNaming, "PUT", path, "none", `{"nodeName":"n-%03d"}`); status != 404 {
		t.Fatalf("a class that is not there: %d", status)
	}
}
