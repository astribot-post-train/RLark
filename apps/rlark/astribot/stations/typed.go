package stations

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
)

func getTyped[T any](ctx context.Context, resource dynamic.ResourceInterface, name string) (T, error) {
	var object T
	raw, err := resource.Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		err = runtime.DefaultUnstructuredConverter.FromUnstructured(raw.Object, &object)
	}
	return object, err
}

func listTyped[T any](ctx context.Context, resource dynamic.ResourceInterface) ([]T, error) {
	list, err := resource.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	objects := make([]T, len(list.Items))
	for i := range list.Items {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(list.Items[i].Object, &objects[i]); err != nil {
			return nil, err
		}
	}
	return objects, nil
}
