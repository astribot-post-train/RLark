package release

import (
	"context"
	"errors"

	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ErrRefused is a write the management plane must not take as it is (a required value missing, a version
// the catalog does not have): asking again does not help.
var ErrRefused = errors.New("refused")

// retryWrite writes until the management plane takes it: a write that conflicts with another (the object
// changed meanwhile) or meets the plane busy or unreachable is asked again until the stage's time is up; one it
// refuses (ErrRefused, forbidden, invalid, absent) is not.
func (r *Run) retryWrite(ctx context.Context, write func() error) error {
	return r.wait(ctx, "a write", r.Timeout, func() (string, error) {
		err := write()
		switch {
		case err == nil:
			return "", nil
		case errors.Is(err, ErrRefused), errors.Is(err, nodeagent.ErrImageDeclarationChanged),
			apierrors.IsForbidden(err), apierrors.IsInvalid(err), apierrors.IsNotFound(err),
			apierrors.IsBadRequest(err), apierrors.IsUnauthorized(err), apierrors.IsAlreadyExists(err):
			return "", err
		}
		return err.Error(), nil
	})
}

// writer is a typed client of one kind of object in one namespace.
type writer[T any] interface {
	Create(context.Context, T, metav1.CreateOptions) (T, error)
	Update(context.Context, T, metav1.UpdateOptions) (T, error)
}

// createOrUpdate writes object through client, its namespace's, which core makes first if it is absent.
func createOrUpdate[T interface{ GetNamespace() string }](ctx context.Context, core kubernetes.Interface, client writer[T], object T) error {
	if err := createNamespace(ctx, core, object.GetNamespace()); err != nil {
		return err
	}
	_, err := client.Create(ctx, object, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		_, err = client.Update(ctx, object, metav1.UpdateOptions{})
	}
	return err
}

func createNamespace(ctx context.Context, core kubernetes.Interface, name string) error {
	_, err := core.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}
