package clusterupgrade

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/wait"
)

// ErrExecutorInterrupted is retryable by the same Job. It denotes a Pod
// being removed or replaced while an upgrade is in progress.
var ErrExecutorInterrupted = errors.New("upgrade executor Pod was interrupted")

// TemporaryAPIError reports an API or network failure that may pass by itself.
func TemporaryAPIError(err error) bool {
	overloaded := apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) || apierrors.IsTooManyRequests(err)
	failing := apierrors.IsServiceUnavailable(err) || apierrors.IsInternalError(err)
	var answer apierrors.APIStatus
	badGateway := errors.As(err, &answer) &&
		slices.Contains([]int32{http.StatusBadGateway, http.StatusGatewayTimeout}, answer.Status().Code)
	var network net.Error
	unreachable := errors.As(err, &network) && !errors.Is(err, context.Canceled)
	return overloaded || failing || badGateway || unreachable
}

// RetryMemberAPI repeats action for at most 45 seconds while the member API refuses it temporarily.
func RetryMemberAPI(ctx context.Context, action func(context.Context) error) error {
	retryCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var last error
	err := wait.PollUntilContextCancel(retryCtx, time.Second, true, func(call context.Context) (bool, error) {
		last = action(call)
		if TemporaryAPIError(last) {
			return false, nil
		}
		return last == nil, last
	})
	if TemporaryAPIError(last) {
		return errors.Join(err, last)
	}
	return last
}

func ReadMemberAPI[T any](ctx context.Context, read func(context.Context) (T, error)) (T, error) {
	var value T
	err := RetryMemberAPI(ctx, func(call context.Context) (err error) {
		value, err = read(call)
		return err
	})
	return value, err
}

// Interrupted reports an attempt whose Pod must leave its Lease held, so that
// the Job's next Pod can resume it.
func Interrupted(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, ErrExecutorInterrupted) || errors.Is(err, ErrLeaseLost)
}

// ExecutorInterrupted marks an error that the Job's next Pod may not meet
// again, which includes an outage of the member API.
func ExecutorInterrupted(ctx context.Context, err error) error {
	if Interrupted(ctx, err) || TemporaryAPIError(err) {
		return errors.Join(ErrExecutorInterrupted, context.Cause(ctx), err)
	}
	return err
}
