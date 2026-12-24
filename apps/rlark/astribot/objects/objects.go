// Package objects reads objects of the dynamic client into their API types.
package objects

import (
	"context"
	"fmt"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
)

// The rlinf.io resources of the management plane, as dynamic clients name them.
var (
	ClusterGVR = rlark.GroupVersion.WithResource("clusters")
	NodeGVR    = rlark.GroupVersion.WithResource("nodes")
	AddonGVR   = rlark.GroupVersion.WithResource("addons")
)

// Typed is object as its API type.
func Typed[T any](object *unstructured.Unstructured) (T, error) {
	var typed T
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &typed); err != nil {
		return typed, fmt.Errorf("%s %s/%s: %w", object.GetKind(), object.GetNamespace(), object.GetName(), err)
	}
	return typed, nil
}

// TypedList is each of items as its API type.
func TypedList[T any](items []unstructured.Unstructured) ([]T, error) {
	typed := make([]T, len(items))
	for i := range items {
		var err error
		if typed[i], err = Typed[T](&items[i]); err != nil {
			return nil, err
		}
	}
	return typed, nil
}

// Get reads the object name of resource.
func Get[T any](ctx context.Context, resource dynamic.ResourceInterface, name string) (T, error) {
	object, err := resource.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		var none T
		return none, err
	}
	return Typed[T](object)
}

// List reads the objects of resource that options select.
func List[T any](ctx context.Context, resource dynamic.ResourceInterface, options metav1.ListOptions) ([]T, error) {
	list, err := resource.List(ctx, options)
	if err != nil {
		return nil, err
	}
	return TypedList[T](list.Items)
}
