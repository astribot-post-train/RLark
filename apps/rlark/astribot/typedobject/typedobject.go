// Package typedobject reads and writes objects of the management plane in their API types through a dynamic client.
package typedobject

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
)

// Decode is an object the dynamic client read in its API type T.
func Decode[T any](object *unstructured.Unstructured) (T, error) {
	var typed T
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &typed); err != nil {
		return typed, fmt.Errorf("%s %s/%s: %w", object.GetKind(), object.GetNamespace(), object.GetName(), err)
	}
	return typed, nil
}

// DecodeAll decodes the items of a list, all or none.
func DecodeAll[T any](items []unstructured.Unstructured) ([]T, error) {
	typed := make([]T, len(items))
	for i := range items {
		var err error
		if typed[i], err = Decode[T](&items[i]); err != nil {
			return nil, err
		}
	}
	return typed, nil
}

// Encode is a typed object, given by pointer, as the dynamic client writes it.
func Encode(typed any) (*unstructured.Unstructured, error) {
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(typed)
	return &unstructured.Unstructured{Object: content}, err
}

// Get reads one object; the error of a read is the API's own.
func Get[T any](ctx context.Context, resource dynamic.ResourceInterface, name string) (T, error) {
	object, err := resource.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		var none T
		return none, err
	}
	return Decode[T](object)
}

// List reads the objects options select.
func List[T any](ctx context.Context, resource dynamic.ResourceInterface, options metav1.ListOptions) ([]T, error) {
	list, err := resource.List(ctx, options)
	if err != nil {
		return nil, err
	}
	return DecodeAll[T](list.Items)
}

// ListAll reads every object of the resource; its error says that listing what failed.
func ListAll[T any](ctx context.Context, resource dynamic.ResourceInterface, what string) ([]T, error) {
	all, err := List[T](ctx, resource, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", what, err)
	}
	return all, nil
}

// Update writes a typed object back and answers it as stored; its resourceVersion makes a concurrent writer lose.
func Update[T any](ctx context.Context, resource dynamic.ResourceInterface, typed *T) (T, error) {
	return write(typed, func(object *unstructured.Unstructured) (*unstructured.Unstructured, error) {
		return resource.Update(ctx, object, metav1.UpdateOptions{})
	})
}

// UpdateStatus is Update of the status alone.
func UpdateStatus[T any](ctx context.Context, resource dynamic.ResourceInterface, typed *T) (T, error) {
	return write(typed, func(object *unstructured.Unstructured) (*unstructured.Unstructured, error) {
		return resource.UpdateStatus(ctx, object, metav1.UpdateOptions{})
	})
}

// Create writes a new typed object, its kind and API version set, and answers it as stored.
func Create[T any](ctx context.Context, resource dynamic.ResourceInterface, typed *T) (T, error) {
	return write(typed, func(object *unstructured.Unstructured) (*unstructured.Unstructured, error) {
		return resource.Create(ctx, object, metav1.CreateOptions{})
	})
}

func write[T any](typed *T, send func(*unstructured.Unstructured) (*unstructured.Unstructured, error)) (T, error) {
	object, err := Encode(typed)
	if err == nil {
		object, err = send(object)
	}
	if err != nil {
		var none T
		return none, err
	}
	return Decode[T](object)
}
