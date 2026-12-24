package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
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

// resume goes on with the run of record, which what names, from the stage it stopped at, or refuses to. user, when the
// request gives one, is the account its machine is logged in to with from now on; account is nil for a machine that
// joins by a code.
func resume[T any](
	ctx context.Context, run *stagedRun, what string, status rlarkv1alpha1.StagedRunStatus,
	record T, account *string, user string, update func(context.Context, T, metav1.UpdateOptions) (T, error),
) (T, error) {
	if status.Phase != rlarkv1alpha1.ClusterProvisionFailed {
		return record, refuse.Conflict(what + " is " + string(status.Phase) + ": only a stopped one is retried")
	}
	// The record's stage is of the Gateway that wrote it: one this Gateway has no work for cannot be gone on from.
	if !slices.Contains(run.stages, status.Stage) {
		return record, refuse.Conflict("the recorded stage of " + what + " is invalid")
	}
	if user = strings.TrimSpace(user); account != nil && user != "" && user != *account {
		*account = user
		var err error
		if record, err = update(ctx, record, metav1.UpdateOptions{}); err != nil {
			run.discard()
			return record, fmt.Errorf("change the machine's account: %w", err)
		}
	}
	if !run.start(ctx, status.Stage) {
		return record, refuse.Conflict(what + " is running")
	}
	return record, nil
}
