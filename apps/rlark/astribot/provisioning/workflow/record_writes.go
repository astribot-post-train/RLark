package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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

// changeAccount makes user, when a request gives one, the account the machine of record is logged in to with from now on.
func changeAccount[T any](
	ctx context.Context, record T, account *string, user string, update func(context.Context, T, metav1.UpdateOptions) (T, error),
) (T, error) {
	if user = strings.TrimSpace(user); user == "" || user == *account {
		return record, nil
	}
	*account = user
	written, err := update(ctx, record, metav1.UpdateOptions{})
	if err != nil {
		return record, fmt.Errorf("change the machine's account: %w", err)
	}
	return written, nil
}

// setReceipt records on the run's record, the one of UID owner, the UID of what the run made, once; one that is there
// already must be the same, or the change is refused with replaced.
func setReceipt(record *metav1.ObjectMeta, owner types.UID, annotation, uid, replaced string) error {
	if record.UID != owner {
		return fmt.Errorf("the record %s was replaced", record.Name)
	}
	switch record.Annotations[annotation] {
	case "":
		metav1.SetMetaDataAnnotation(record, annotation, uid)
		return nil
	case uid:
		return errUnchanged
	}
	return errors.New(replaced)
}
