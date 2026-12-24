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

func TestAnAdmissionsIdentityIsItsOwnThenItsClasssThenItsLabels(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	class := func(name string, spec stationv1alpha1.NodeClassSpec) *stationv1alpha1.NodeClass {
		return &stationv1alpha1.NodeClass{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: spec}
	}
	modelLabel := func(model string) map[string]string { return map[string]string{stationv1alpha1.RobotModelLabel: model} }
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&stationv1alpha1.RobotModel{ObjectMeta: metav1.ObjectMeta{Name: "s1u"}},
		class("named", stationv1alpha1.NodeClassSpec{Model: "s1u"}),
		class("unknown", stationv1alpha1.NodeClassSpec{Model: "other"}),
		class("labelled", stationv1alpha1.NodeClassSpec{Labels: modelLabel("unregistered")}),
		class("plain", stationv1alpha1.NodeClassSpec{}),
	).Build()
	robot, server := stationv1alpha1.MachineCategoryRobot, stationv1alpha1.MachineCategoryServer
	for name, test := range map[string]struct {
		spec stationv1alpha1.NodeAdmissionSpec
		want declaredIdentity
	}{
		"its own":                   {stationv1alpha1.NodeAdmissionSpec{Machine: &stationv1alpha1.NodeMachine{Category: robot, Model: "s1u"}, NodeClass: "unknown"}, declaredIdentity{kind: "Robot", model: "s1u"}},
		"its own, unregistered":     {stationv1alpha1.NodeAdmissionSpec{Machine: &stationv1alpha1.NodeMachine{Category: robot, Model: "other"}}, declaredIdentity{"Robot", "other", "UnknownModel"}},
		"a server's model":          {stationv1alpha1.NodeAdmissionSpec{Machine: &stationv1alpha1.NodeMachine{Category: server, Model: "gpu"}}, declaredIdentity{kind: "Server", model: "gpu"}},
		"its class's":               {stationv1alpha1.NodeAdmissionSpec{NodeClass: "named", Labels: modelLabel("other")}, declaredIdentity{kind: "Robot", model: "s1u"}},
		"its class's, unregistered": {stationv1alpha1.NodeAdmissionSpec{NodeClass: "unknown"}, declaredIdentity{"Robot", "other", "UnknownModel"}},
		"its class's labels":        {stationv1alpha1.NodeAdmissionSpec{NodeClass: "labelled"}, declaredIdentity{kind: "Robot", model: "unregistered"}},
		"a class that is gone":      {stationv1alpha1.NodeAdmissionSpec{NodeClass: "gone"}, declaredIdentity{problem: "DesiredUnknown"}},
		"its labels":                {stationv1alpha1.NodeAdmissionSpec{NodeClass: "plain", Labels: map[string]string{rlarkv1alpha1.LabelNodeCategory: "gpu"}}, declaredIdentity{kind: "Server"}},
		"nothing":                   {stationv1alpha1.NodeAdmissionSpec{}, declaredIdentity{}},
	} {
		got, err := declaredMachineIdentity(context.Background(), reader, &stationv1alpha1.NodeAdmission{Spec: test.spec})
		if err != nil || got != test.want {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, test.want)
		}
	}
}
