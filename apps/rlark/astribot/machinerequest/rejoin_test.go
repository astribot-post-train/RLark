package machinerequest

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

func TestARobotRejoinsOnlyUnderAClassThatStatesItsKindAndModel(t *testing.T) {
	object := func(kind, name string, spec, status map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": kind,
			"metadata": map[string]any{"name": name}, "spec": spec, "status": status}}
	}
	labels := map[string]any{"rlark.io/robot-model": "s1u", "rlark.io/node-category": "robot"}
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(),
		object("NodeAdmission", "s1u-388", map[string]any{"clusterID": "a", "serial": "88", "machine": map[string]any{"category": "Robot", "model": "s1u"}},
			map[string]any{"phase": "Joined"}),
		object("NodeClass", "labels-only", map[string]any{"labels": labels}, nil),
		object("NodeClass", "no-model", map[string]any{"kind": "Robot", "labels": labels}, nil),
		object("NodeClass", "server", map[string]any{"kind": "Server", "model": "s1u"}, nil))
	service := Service{
		NodeClasses: client.Resource(stationidentity.NodeClassGVR),
		Admissions:  func(string) dynamic.ResourceInterface { return client.Resource(stationidentity.NodeAdmissionGVR) },
	}
	for _, class := range []string{"labels-only", "no-model", "server", "missing"} {
		refused := service.rejoinIdentityMatches(t.Context(), rejoin{
			RejoinRequest: RejoinRequest{ClusterID: "a", RobotModel: "s1u"}, className: class,
			machine: stationv1alpha1.Machine{ObjectMeta: metav1.ObjectMeta{Name: "lab-88"},
				Status: stationv1alpha1.MachineStatus{NodeName: "s1u-388", Serial: "88"}},
		})
		if refused == nil || refused.Code != "ROBOT_NODE_CLASS_REQUIRED" {
			t.Errorf("%s: %+v", class, refused)
		}
	}
}

func TestARobotRejoinsOnlyAsItsClassesModel(t *testing.T) {
	for _, test := range []struct{ admitted, requested, class, code string }{
		{"s1u", "", "s1u", ""},
		{"legacy-s1u", "s1u", "s1u", ""},
		{"legacy-s1u", "", "s1u", "ROBOT_MODEL_MISMATCH"},
		{"s1u", "other", "s1u", "ROBOT_MODEL_MISMATCH"},
	} {
		code := ""
		if refused := rejoinModelRefusal(test.admitted, test.requested, test.class); refused != nil {
			code = refused.Code
		}
		if code != test.code {
			t.Errorf("%+v: %q", test, code)
		}
	}
}
