package stations

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
)

// Typed reads an object of the dynamic client into its API type.
func Typed[T any](object *unstructured.Unstructured) (T, error) {
	var typed T
	err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &typed)
	return typed, err
}

func getTyped[T any](ctx context.Context, resource dynamic.ResourceInterface, name string) (T, error) {
	object, err := resource.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		var none T
		return none, err
	}
	return Typed[T](object)
}

func listTyped[T any](ctx context.Context, resource dynamic.ResourceInterface) ([]T, error) {
	list, err := resource.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	objects := make([]T, len(list.Items))
	for i := range list.Items {
		if objects[i], err = Typed[T](&list.Items[i]); err != nil {
			return nil, err
		}
	}
	return objects, nil
}
