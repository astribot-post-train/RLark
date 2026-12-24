// Package kubewrite creates or changes Kubernetes objects through their typed clients.
package kubewrite

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

// CreateNamespace makes the namespace where there is none.
func CreateNamespace(ctx context.Context, cluster kubernetes.Interface, name string) error {
	_, err := cluster.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

// objects is the client of one kind of object.
type objects[T metav1.Object] interface {
	Get(ctx context.Context, name string, options metav1.GetOptions) (T, error)
	Create(ctx context.Context, object T, options metav1.CreateOptions) (T, error)
	Update(ctx context.Context, object T, options metav1.UpdateOptions) (T, error)
}

// Upsert creates the object, or lets change bring the one there already up to date.
func Upsert[T metav1.Object](ctx context.Context, client objects[T], desired T, change func(current T)) error {
	current, err := client.Get(ctx, desired.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = client.Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	change(current)
	_, err = client.Update(ctx, current, metav1.UpdateOptions{})
	return err
}

// Amend writes the object of template's name, or template itself where there is none, as change leaves it. Nothing is
// written when change refuses it or leaves an object that is there as it was; when another writer was faster, change
// judges the object anew.
func Amend[T interface {
	metav1.Object
	runtime.Object
}](ctx context.Context, client objects[T], template T, change func(current T) error) error {
	writtenMeanwhile := func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }
	return retry.OnError(retry.DefaultBackoff, writtenMeanwhile, func() error {
		current, err := client.Get(ctx, template.GetName(), metav1.GetOptions{})
		absent := apierrors.IsNotFound(err)
		if absent {
			current = template.DeepCopyObject().(T)
		} else if err != nil {
			return err
		}
		read := current.DeepCopyObject()
		if err := change(current); err != nil {
			return err
		}
		if absent {
			_, err = client.Create(ctx, current, metav1.CreateOptions{})
			return err
		}
		if equality.Semantic.DeepEqual(read, current) {
			return nil
		}
		_, err = client.Update(ctx, current, metav1.UpdateOptions{})
		return err
	})
}
