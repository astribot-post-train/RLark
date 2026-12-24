package rollout

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestMayWaitForImageOfReplicatedWorkloads(t *testing.T) {
	for _, test := range []struct {
		workload client.Object
		want     bool
	}{
		{&appsv1.Deployment{Status: appsv1.DeploymentStatus{Replicas: 2, ReadyReplicas: 2}}, false},
		{&appsv1.Deployment{Status: appsv1.DeploymentStatus{Replicas: 2, ReadyReplicas: 1}}, true},
		{&appsv1.StatefulSet{Status: appsv1.StatefulSetStatus{Replicas: 1, ReadyReplicas: 1}}, false},
		{&appsv1.StatefulSet{Status: appsv1.StatefulSetStatus{Replicas: 1}}, true},
		{&corev1.ConfigMap{}, false},
	} {
		if got, err := MayWaitForImage(context.Background(), nil, test.workload); err != nil || got != test.want {
			t.Errorf("MayWaitForImage(%T) = %v %v, want %v", test.workload, got, err, test.want)
		}
	}
}
