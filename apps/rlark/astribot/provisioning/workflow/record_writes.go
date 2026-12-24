package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// errUnchanged is a change that found nothing to write.
var errUnchanged = errors.New("nothing to change")

// changeObject reads the object of that name, changes it and writes it back (write is its client's Update or
// UpdateStatus), and starts over from the read when another write came between.
func changeObject[T any](
	ctx context.Context, name string, get func(context.Context, string, metav1.GetOptions) (T, error),
	write func(context.Context, T, metav1.UpdateOptions) (T, error), change func(T) error,
) error {
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		object, err := get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if err := change(object); err != nil {
			return err
		}
		_, err = write(ctx, object, metav1.UpdateOptions{})
		return err
	})
	if errors.Is(err, errUnchanged) {
		return nil
	}
	return err
}

// deleteAsRead deletes the object only if it is still the one read, of that UID and unchanged; one that is gone is no error.
func deleteAsRead(
	ctx context.Context, object metav1.Object, remove func(context.Context, string, metav1.DeleteOptions) error,
) error {
	uid, version := object.GetUID(), object.GetResourceVersion()
	asRead := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &version}}
	return client.IgnoreNotFound(remove(ctx, object.GetName(), asRead))
}

// resume goes on with the stopped run of record, which what names, from its stage. user, when the request gives one, is
// the account its machine is logged in to with from now on; account is nil for a machine that joins by a code.
func resume[T any](
	ctx context.Context, run *stagedRun, what, stage string,
	record T, account *string, user string, update func(context.Context, T, metav1.UpdateOptions) (T, error),
) (T, error) {
	if user = strings.TrimSpace(user); account != nil && user != "" && user != *account {
		*account = user
		var err error
		if record, err = update(ctx, record, metav1.UpdateOptions{}); err != nil {
			run.discard()
			return record, fmt.Errorf("change the machine's account: %w", err)
		}
	}
	if !run.start(ctx, stage) {
		return record, conflict(what + " is running")
	}
	return record, nil
}

// setReceipt records on the object the UID of what the run made, once; one that is there already must be the same, or
// the change is refused with replaced.
func setReceipt(object *metav1.ObjectMeta, annotation, uid, replaced string) error {
	switch object.Annotations[annotation] {
	case "":
		metav1.SetMetaDataAnnotation(object, annotation, uid)
		return nil
	case uid:
		return errUnchanged
	}
	return errors.New(replaced)
}
