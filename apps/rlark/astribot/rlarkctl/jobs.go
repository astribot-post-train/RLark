package rlarkctl

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/spf13/cobra"
)

func jobPath(name string) string { return crds + "jobs/" + url.PathEscape(name) }

// jobWait waits for Jobs to reach a phase.
func (o *options) jobWait(list operation) *cobra.Command {
	until := waitFor{ending: ending{field: "status.phase"}}
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "wait <name...>", Short: "Wait until Jobs reach a phase",
		Long: `Wait until Jobs reach a phase; one they are in already ends it at once. What was just asked of a Job is waited for with
--wait of job create, start, stop and restart.`,
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			targets, err := o.pick(cmd.Context(), c, list, nil, args)
			if err != nil {
				return err
			}
			return inTurn(targets, func(target picked) error {
				return c.follow(cmd, until, jobPath(target.name), record{}, timeout)
			})
		}),
	}
	o.selectFlag(cmd)
	cmd.Flags().StringSliceVar(&until.done, "until", []string{"Running", "Succeeded"}, "The phases that end the wait")
	cmd.Flags().StringSliceVar(&until.failed, "fail", []string{"Failed"}, "The phases that fail it")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "How long to wait for each")
	return cmd
}

// jobCleanStart is the console's start of a failed Job: stop it, wait until none of its workers is left, start it.
func (o *options) jobCleanStart(list operation) *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "clean-start <name...>", Short: "Stop Jobs, wait until no worker is left, and start them (a failed Job's start)",
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			targets, err := o.agree(cmd, c, list, nil, args, "Stop and start", "\nTheir workers end.")
			if err != nil {
				return err
			}
			return inTurn(targets, func(target picked) error { return c.cleanStart(cmd, target.name, timeout) })
		}),
	}
	o.selectFlag(cmd)
	cmd.Flags().DurationVar(&timeout, "timeout", 2*time.Minute, "How long to wait for a Job's workers to end")
	return cmd
}

func (c *client) cleanStart(cmd *cobra.Command, name string, timeout time.Duration) error {
	ctx := cmd.Context()
	answer, err := c.call(ctx, http.MethodPatch, jobPath(name), suspended(true))
	if err != nil {
		return err
	}
	if err := c.startOnceStopped(ctx, name, answer, timeout); err != nil {
		return fmt.Errorf("stopped and not started: %w", err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), "started", name)
	return nil
}

// startOnceStopped starts a Job when none of its workers is left; answer is the one that stopped it.
func (c *client) startOnceStopped(ctx context.Context, name string, answer any, timeout time.Duration) error {
	stopped, err := typed[rlark.Job](answer)
	if err != nil {
		return err
	}
	err = poll(ctx, timeout, pollInterval, func() (bool, error) {
		job, err := read[rlark.Job](ctx, c, jobPath(name))
		if err != nil {
			return false, unlessRetryable(err)
		}
		hasWorkers := slices.ContainsFunc(job.Status.Tasks, func(task rlark.JobTaskStatus) bool {
			return task.Phase == rlark.TaskPhaseRunning
		})
		return job.Status.Phase == rlark.JobPhaseStopped && !hasWorkers && job.Status.ObservedGeneration >= stopped.Generation, nil
	})
	if err != nil {
		return err
	}
	_, err = c.call(ctx, http.MethodPost, jobPath(name)+"/start", nil)
	return err
}
