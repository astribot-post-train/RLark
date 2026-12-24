// Package typed reads objects of the dynamic client as their API types.
package typed

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
)

func From[T any](object *unstructured.Unstructured) (T, error) {
	var out T
	err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &out)
	return out, err
}

func FromAll[T any](items []unstructured.Unstructured) ([]T, error) {
	out := make([]T, len(items))
	for i := range items {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(items[i].Object, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func Get[T any](ctx context.Context, resource dynamic.ResourceInterface, name string) (T, error) {
	object, err := resource.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		var none T
		return none, err
	}
	return From[T](object)
}

func List[T any](ctx context.Context, resource dynamic.ResourceInterface, options metav1.ListOptions) ([]T, error) {
	list, err := resource.List(ctx, options)
	if err != nil {
		return nil, err
	}
	return FromAll[T](list.Items)
}
