package task

import (
	"context"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	raykubernetes "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
)

// podStartFailureHandler treats a warning as a hint to re-read the same Pod
// incarnation. A replaced Pod cannot inherit the event.
func podStartFailureHandler(scope KubernetesObservationScope) handler.TypedEventHandler[client.Object, runtimeObservationRequest] {
	return handler.TypedEnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []runtimeObservationRequest {
		report, ok := object.(*corev1.Event)
		if !ok || report.Namespace != scope.Namespace || report.Type != corev1.EventTypeWarning {
			return nil
		}
		pod := report.InvolvedObject
		if pod.Kind != "Pod" || pod.Namespace != scope.Namespace || pod.Name == "" || pod.UID == "" {
			return nil
		}
		if !slices.Contains(raykubernetes.PendingReasons, report.Reason) {
			return nil
		}
		return []runtimeObservationRequest{{Key: types.NamespacedName{Namespace: pod.Namespace, Name: pod.Name}, UID: pod.UID, Pod: true}}
	})
}
