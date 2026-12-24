package machinerequest

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

func TestARobotRejoinsOnlyUnderAClassThatStatesItsKindAndModel(t *testing.T) {
	labels := map[string]any{"rlark.io/robot-model": "s1u", "rlark.io/node-category": "robot"}
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(),
		stationObject("NodeAdmission", "s1u-388", map[string]any{"clusterID": "a", "serial": "88", "machine": map[string]any{"category": "Robot", "model": "s1u"}},
			map[string]any{"phase": "Joined"}),
		stationObject("NodeClass", "labels-only", map[string]any{"labels": labels}, nil),
		stationObject("NodeClass", "no-model", map[string]any{"kind": "Robot", "labels": labels}, nil),
		stationObject("NodeClass", "server", map[string]any{"kind": "Server", "model": "s1u"}, nil))
	service := rejoinTestService(client)
	for _, class := range []string{"labels-only", "no-model", "server", "missing"} {
		refused := service.rejoinIdentityMatches(t.Context(), rejoinTestRequest(class, "s1u"))
		if refused == nil || refused.Code != "ROBOT_NODE_CLASS_REQUIRED" {
			t.Errorf("%s: %+v", class, refused)
		}
	}
}

func TestARobotRejoinsOnlyAsItsClassesModel(t *testing.T) {
	for _, test := range []struct{ admitted, requested, code string }{
		{"s1u", "", "UNKNOWN_ROBOT_MODEL"}, // past the models that agree: none is registered here
		{"s1u", "s1u", "UNKNOWN_ROBOT_MODEL"},
		{"other", "s1u", "ROBOT_MODEL_MISMATCH"},
		{"other", "", "ROBOT_MODEL_MISMATCH"},
		{"s1u", "other", "ROBOT_MODEL_MISMATCH"},
	} {
		client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(),
			stationObject("NodeAdmission", "s1u-388", map[string]any{"clusterID": "a", "serial": "88",
				"machine": map[string]any{"category": "Robot", "model": test.admitted}}, map[string]any{"phase": "Joined"}),
			stationObject("NodeClass", "s1u", map[string]any{"kind": "Robot", "model": "s1u"}, nil))
		refused := rejoinTestService(client).rejoinIdentityMatches(t.Context(), rejoinTestRequest("s1u", test.requested))
		if refused == nil || refused.Code != test.code {
			t.Errorf("%+v: %+v", test, refused)
		}
	}
}

func stationObject(kind, name string, spec, status map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": kind,
		"metadata": map[string]any{"name": name}, "spec": spec, "status": status}}
}

func rejoinTestService(client dynamic.Interface) Service {
	return Service{
		NodeClasses: client.Resource(stationidentity.NodeClassGVR), RobotModels: client.Resource(stations.RobotModelsResource),
		Admissions: func(string) dynamic.ResourceInterface { return client.Resource(stationidentity.NodeAdmissionGVR) },
	}
}

func rejoinTestRequest(class, model string) rejoin {
	return rejoin{
		RejoinRequest: RejoinRequest{ClusterID: "a", RobotModel: model}, className: class,
		machine: stationv1alpha1.Machine{ObjectMeta: metav1.ObjectMeta{Name: "lab-88"},
			Status: stationv1alpha1.MachineStatus{NodeName: "s1u-388", Serial: "88"}},
	}
}
