package controller

import (
	"context"
	"testing"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestANodesIdentityIsComparedWithWhatItsAdmissionDeclares(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	class := func(name string, kind stationv1alpha1.MachineCategory, model string) *stationv1alpha1.NodeClass {
		return &stationv1alpha1.NodeClass{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: stationv1alpha1.NodeClassSpec{Kind: kind, Model: model}}
	}
	robot, server := stationv1alpha1.MachineCategoryRobot, stationv1alpha1.MachineCategoryServer
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&stationv1alpha1.RobotModel{ObjectMeta: metav1.ObjectMeta{Name: "s1u"}},
		class("s1u", robot, "s1u"), class("unregistered", robot, "other"), class("server", server, ""),
	).Build()
	of := func(class string, labels map[string]string) *stationv1alpha1.NodeAdmission {
		return &stationv1alpha1.NodeAdmission{Spec: stationv1alpha1.NodeAdmissionSpec{NodeClass: class, Labels: labels}}
	}
	gpu := map[string]string{rlarkv1alpha1.LabelNodeCategory: "gpu"}
	declares := func(category stationv1alpha1.MachineCategory, model string) *stationv1alpha1.NodeAdmission {
		return &stationv1alpha1.NodeAdmission{Spec: stationv1alpha1.NodeAdmissionSpec{Machine: &stationv1alpha1.NodeMachine{Category: category, Model: model}}}
	}
	for name, test := range map[string]struct {
		admission       *stationv1alpha1.NodeAdmission
		category, model string
		reason          string
	}{
		"its own":                     {declares(robot, "s1u"), "Robot", "s1u", "Matched"},
		"another category":            {declares(robot, "s1u"), "Server", "s1u", "Mismatch"},
		"another model":               {declares(robot, "s1u"), "Robot", "other", "Mismatch"},
		"an unregistered model":       {declares(robot, "other"), "Robot", "other", "UnknownModel"},
		"a server's model":            {declares(server, "gpu"), "Server", "gpu", "Matched"},
		"a server of any model":       {declares(server, ""), "Server", "gpu", "Matched"},
		"its class's":                 {of("s1u", nil), "Robot", "s1u", "Matched"},
		"not its class's":             {of("s1u", nil), "Server", "gpu", "Mismatch"},
		"its class's, not its labels": {of("s1u", gpu), "Robot", "s1u", "Matched"},
		"its class's, unregistered":   {of("unregistered", nil), "Robot", "other", "UnknownModel"},
		"a class that is gone":        {of("gone", gpu), "Server", "", "DesiredUnknown"},
		"its labels":                  {of("", gpu), "Server", "", "Matched"},
		"not its labels":              {of("", gpu), "Robot", "s1u", "Mismatch"},
		"its labels beside its class": {of("server", gpu), "Server", "", "Matched"},
		"nothing":                     {of("", nil), "Robot", "s1u", "DesiredUnknown"},
		"no admission":                {nil, "Robot", "s1u", "DesiredUnknown"},
	} {
		observation := &stationv1alpha1.NodeObservation{Identity: &stationv1alpha1.NodeIdentityObservation{Category: test.category, Model: test.model}}
		got, err := machineIdentityCondition(context.Background(), reader, test.admission, observation, true)
		if err != nil || got.Reason != test.reason {
			t.Errorf("%s: %+v, %v, want %s", name, got, err, test.reason)
		}
	}
}
