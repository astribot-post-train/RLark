package rlarkctl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	jobs "github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/job"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// pollInterval is how often an object waited for is read; the console reads most of them this often.
var pollInterval = 2 * time.Second

// poll calls check every interval until it says done or fails, or timeout passes.
func poll(ctx context.Context, timeout, interval time.Duration, check func() (done bool, err error)) error {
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

// unlessRetryable is the error a wait ends with: nil for a read that may succeed the next time (a restarting Gateway,
// an operation that cannot be read yet).
func unlessRetryable(err error) error {
	var refused *apiError
	if errors.As(err, &refused) && refused.status != http.StatusNotFound && refused.status < 500 {
		return err
	}
	return nil
}

// follow reads path until w's field is one of done, or of failed; answered is of what started it, for w's fresh. A read
// that fails ten times in a row ends it: a mistyped path of the wait command is not found for as long as it is asked for.
func (c *client) follow(cmd *cobra.Command, w waitFor, path string, answered record, timeout time.Duration) error {
	last, failures := "", 0
	return poll(cmd.Context(), timeout, pollInterval, func() (bool, error) {
		answer, err := c.call(cmd.Context(), http.MethodGet, path, nil)
		if err != nil {
			if failures++; failures < 10 {
				err = unlessRetryable(err)
			}
			return false, err
		}
		failures = 0
		if w.fresh != nil {
			if fresh, err := w.fresh(cmd.Context(), c, answered, answer); err != nil || !fresh {
				return false, unlessRetryable(err)
			}
		}
		is := text(answer, w.field)
		if is != last {
			address, _, _ := strings.Cut(path, "?")
			fmt.Fprintln(cmd.ErrOrStderr(),
				time.Now().Format(time.TimeOnly), address, cmp.Or(is, "-"), text(answer, "status.stage"))
			last = is
		}
		if slices.Contains(w.failed, is) {
			_ = printValue(cmd.ErrOrStderr(), statusOf(answer), "yaml")
			return false, fmt.Errorf("it is %s", is)
		}
		return slices.Contains(w.done, is), nil
	})
}

// statusOf is what the object in an answer says of itself: its status, or the whole answer when it has none.
func statusOf(answer any) any {
	if status := lookup(objectOf(answer), "status"); status != nil {
		return status
	}
	return answer
}

// objectOf is the object in an answer, which some routes put under data.
func objectOf(answer any) any {
	if inner, ok := lookup(answer, "data").(object); ok {
		return inner
	}
	return answer
}

// record is an object of the API by its metadata: its name, and what tells one version of it from another.
type record struct {
	metav1.ObjectMeta `json:"metadata"`
}

func recordOf(answer any) (record, error) { return typed[record](objectOf(answer)) }

// ofGeneration: the Job read is the answer's, and its status of the answer's generation.
func ofGeneration(_ context.Context, _ *client, answered record, answer any) (bool, error) {
	job, err := typed[rlark.Job](answer)
	return job.UID == answered.UID && job.Status.ObservedGeneration >= answered.Generation, err
}

// writtenSince: a retry answers with the record as it stopped, and writes to it when it has begun.
func writtenSince(_ context.Context, _ *client, answered record, answer any) (bool, error) {
	now, err := recordOf(answer)
	return now.ResourceVersion != answered.ResourceVersion, err
}

// ofRestart: the Job has a Task of its last restart for every role, in the phase that the Job's status gives the role.
// A restart does not raise a running Job's generation, and until the new Tasks report the status is of the ended ones.
func ofRestart(ctx context.Context, c *client, _ record, answer any) (bool, error) {
	job, err := typed[rlark.Job](answer)
	if err != nil {
		return false, err
	}
	tasks, err := readList[rlark.Task](ctx, c, crds+"tasks", url.Values{"labelSelector": {"rlinf.io/job=" + job.Name}}, items)
	if err != nil {
		return false, err
	}
	for _, role := range job.Status.Tasks {
		reporting := 0
		for _, task := range tasks {
			restarted := task.Annotations[jobs.RestartedAtAnnotation] == job.Annotations[jobs.RestartedAtAnnotation]
			if restarted && task.Name == utils.ChildName(job.Name, role.Name) && task.Status.Phase == role.Phase {
				reporting++
			}
		}
		if reporting != 1 {
			return false, nil
		}
	}
	return len(job.Status.Tasks) > 0, nil
}

// waitCommand waits for any object of the API.
func (o *options) waitCommand() *cobra.Command {
	var until waitFor
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "wait <path>", Short: "Wait until a field of an object of the API has a value", Args: cobra.ExactArgs(1),
		Example: "  rlarkctl wait /api/v1/upgrade-jobs/<name> --until Succeeded --fail Failed",
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			return c.follow(cmd, until, args[0], record{}, timeout)
		}),
	}
	o.target.flags(cmd.Flags())
	cmd.Flags().StringVar(&until.field, "field", "status.phase", "The field's path, metadata.labels[rlark.io/power-state] too")
	cmd.Flags().StringSliceVar(&until.done, "until", nil, "The values that end the wait")
	cmd.Flags().StringSliceVar(&until.failed, "fail", nil, "The values that fail it")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "How long to wait")
	_ = cmd.MarkFlagRequired("until")
	return cmd
}
