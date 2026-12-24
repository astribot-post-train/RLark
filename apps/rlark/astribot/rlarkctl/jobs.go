package rlarkctl

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/spf13/cobra"
)

func jobPath(name string) string { return crds + "jobs/" + url.PathEscape(name) }

// jobWait waits for Jobs to reach a phase.
func (o *options) jobWait(list operation) *cobra.Command {
	var until, fail []string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "wait <name...>", Short: "Wait until Jobs reach a phase",
		Long: "Wait until Jobs reach a phase; one they are in already ends it at once. What was just asked of a Job is waited for with\n--wait of job create, start, stop and restart.",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			targets, err := o.pick(cmd.Context(), c, list, nil, args)
			if err != nil {
				return err
			}
			return inTurn(targets, func(target picked) error {
				return c.follow(cmd, waitFor{field: "status.phase", done: until, failed: fail}, jobPath(target.name), nil, timeout)
			})
		},
	}
	o.selectFlag(cmd)
	cmd.Flags().StringSliceVar(&until, "until", []string{"Running", "Succeeded"}, "The phases that end the wait")
	cmd.Flags().StringSliceVar(&fail, "fail", []string{"Failed"}, "The phases that fail it")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "How long to wait for each")
	return cmd
}

// jobCleanStart is the console's start of a failed Job: stop it, wait until none of its workers is left, start it.
func (o *options) jobCleanStart(list operation) *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "clean-start <name...>", Short: "Stop Jobs, wait until no worker is left, and start them (a failed Job's start)",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, err := o.client()
			if err != nil {
				return err
			}
			targets, err := o.pick(ctx, c, list, nil, args)
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, "Stop and start:"+shown(targets)+"\nTheir workers end."); err != nil {
				return err
			}
			return inTurn(targets, func(target picked) error {
				name := target.name
				stopped, err := c.call(ctx, http.MethodPatch, jobPath(name), decode([]byte(`{"spec":{"suspended":true}}`)))
				if err != nil {
					return err
				}
				err = poll(ctx, timeout, func() (bool, error) {
					job, err := c.call(ctx, http.MethodGet, jobPath(name), nil)
					if err != nil {
						return false, unlessRetryable(err)
					}
					tasks, _ := lookup(job, "status.tasks").([]any)
					running := where(tasks, map[string]string{"phase": "Running"})
					return text(job, "status.phase") == "Stopped" && len(running) == 0 &&
						number(job, "status.observedGeneration") >= number(stopped, "metadata.generation"), nil
				})
				if err != nil {
					return fmt.Errorf("stopped and not started: %w", err)
				}
				if _, err := c.call(ctx, http.MethodPost, jobPath(name)+"/start", nil); err != nil {
					return fmt.Errorf("stopped and not started: %w", err)
				}
				fmt.Fprintln(cmd.OutOrStdout(), "started", name)
				return nil
			})
		},
	}
	o.selectFlag(cmd)
	cmd.Flags().DurationVar(&timeout, "timeout", 2*time.Minute, "How long to wait for a Job's workers to end")
	return cmd
}
