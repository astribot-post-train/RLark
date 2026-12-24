package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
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

// changeAccount makes user, when the request that retries record gives one, the account its machine is logged in to with
// from now on.
func changeAccount[T any](
	ctx context.Context, record T, account *string, user string, update func(context.Context, T, metav1.UpdateOptions) (T, error),
) (T, error) {
	user = strings.TrimSpace(user)
	if user == "" || user == *account {
		return record, nil
	}
	*account = user
	written, err := update(ctx, record, metav1.UpdateOptions{})
	if err != nil {
		return record, fmt.Errorf("change the machine's account: %w", err)
	}
	return written, nil
}
