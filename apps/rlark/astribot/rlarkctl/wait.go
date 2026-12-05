package rlarkctl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// pollInterval is how often an object waited for is read; the console reads most of them this often.
var pollInterval = 2 * time.Second

func waitFlags(cmd *cobra.Command, follow *bool, timeout *time.Duration) {
	cmd.Flags().BoolVar(follow, "wait", false, "Wait until it is done")
	cmd.Flags().DurationVar(timeout, "timeout", 30*time.Minute, "How long to wait")
}

// poll calls check every pollInterval until it says done or fails, or timeout passes.
func poll(ctx context.Context, timeout time.Duration, check func() (done bool, err error)) error {
	return pollEvery(ctx, timeout, pollInterval, check)
}

func pollEvery(ctx context.Context, timeout, interval time.Duration, check func() (done bool, err error)) error {
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("not done after %s", timeout))
	defer cancel()
	for {
		done, err := check()
		if done || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(interval):
		}
	}
}

// retryable: a read that may succeed the next time, which a wait lives through (a restarting Gateway, an operation
// that cannot be read yet).
func retryable(err error) bool {
	var refused *apiError
	return !errors.As(err, &refused) || refused.status == http.StatusNotFound || refused.status >= 500
}

// unlessRetryable is the error a wait ends with.
func unlessRetryable(err error) error {
	if retryable(err) {
		return nil
	}
	return err
}

// follow reads path until w's field is one of done, or of failed; answer is the answer of what started it, or nil.
func (c *client) follow(cmd *cobra.Command, w waitFor, path string, answer any, timeout time.Duration) error {
	last, failures := "", 0
	return poll(cmd.Context(), timeout, func() (bool, error) {
		object, err := c.call(cmd.Context(), http.MethodGet, path, nil)
		if err != nil {
			if failures++; failures >= 10 || !retryable(err) {
				return false, err
			}
			return false, nil
		}
		failures = 0
		if w.fresh != nil {
			if fresh, err := w.fresh(cmd.Context(), c, answer, object); err != nil || !fresh {
				return false, unlessRetryable(err)
			}
		}
		is := text(object, w.field)
		if is != last {
			fmt.Fprintf(cmd.ErrOrStderr(), "%s %s %s %s\n", time.Now().Format(time.TimeOnly), strings.SplitN(path, "?", 2)[0], firstOf(is, "-"), text(object, "status.stage"))
			last = is
		}
		if slices.Contains(w.failed, is) {
			_ = printValue(cmd.ErrOrStderr(), firstOfAny(lookup(object, "data.status"), lookup(object, "status"), object), "yaml")
			return false, fmt.Errorf("it is %s", is)
		}
		return slices.Contains(w.done, is), nil
	})
}

// ofGeneration: the object is the answer's, and its status of the answer's generation.
func ofGeneration(_ context.Context, _ *client, answer, object any) (bool, error) {
	return text(object, "metadata.uid") == text(answer, "metadata.uid") &&
		number(object, "status.observedGeneration") >= number(answer, "metadata.generation"), nil
}

// writtenSince: a retry answers with the record as it stopped, and writes to it when it has begun.
func writtenSince(_ context.Context, _ *client, answer, object any) (bool, error) {
	return text(object, "data.metadata.resourceVersion") != text(answer, "data.metadata.resourceVersion"), nil
}

// ofRestart: every Task of the Job is of its last restart, and the Job's status has the Tasks' phases. A restart of a
// running Job raises no generation, and the status keeps the ended Tasks' phases until the new ones report.
func ofRestart(ctx context.Context, c *client, _, job any) (bool, error) {
	answer, err := c.list(ctx, crds+"tasks", url.Values{"labelSelector": {"rlinf.io/job=" + text(job, "metadata.name")}})
	if err != nil {
		return false, err
	}
	const restarted = "metadata.annotations[rlark.io/restarted-at]"
	tasks, _ := items(answer)
	tasks, _ = selected(tasks, []string{restarted + "=" + text(job, restarted)})
	roles, _ := lookup(job, "status.tasks").([]any)
	for _, role := range roles {
		same, _ := selected(tasks, []string{"metadata.name=" + text(job, "metadata.name") + "-" + text(role, "name"), "status.phase=" + text(role, "phase")})
		if len(same) != 1 {
			return false, nil
		}
	}
	return len(roles) > 0, nil
}

func firstOfAny(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

// waitCommand waits for any object of the API.
func (o *options) waitCommand() *cobra.Command {
	var field string
	var done, failed []string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "wait <path>", Short: "Wait until a field of an object of the API has a value", Args: cobra.ExactArgs(1),
		Example: "  rlarkctl wait /api/v1/upgrade-jobs/<name> --until Succeeded --fail Failed",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			return c.follow(cmd, waitFor{field: field, done: done, failed: failed}, args[0], nil, timeout)
		},
	}
	o.target.flags(cmd.Flags())
	cmd.Flags().StringVar(&field, "field", "status.phase", "The field's path, metadata.labels[rlark.io/power-state] too")
	cmd.Flags().StringSliceVar(&done, "until", nil, "The values that end the wait")
	cmd.Flags().StringSliceVar(&failed, "fail", nil, "The values that fail it")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "How long to wait")
	_ = cmd.MarkFlagRequired("until")
	return cmd
}
