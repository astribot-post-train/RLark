package rlarkctl

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/stationoperator"
	"github.com/spf13/cobra"
)

func applyCommand() *cobra.Command {
	var environmentPath, releasePath, treePath, toPath string
	var back, dryRun bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Bring an environment to its release, stage by stage, reading back each one; stop at the first that does not settle.",
		Long: `Bring an environment to the release its file names (or, with --to, to a state a run recorded before it
changed anything), walking the stages of stages.yaml in order: what differs, then the reading back of it and the
stage's checks, until they hold or the stage times out. It stops at the first stage that does not settle and prints
the command that takes the site back. --dry-run prints what each stage would change and does nothing.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			environment, rel, err := release.LoadEnvironment(environmentPath)
			if err != nil {
				return err
			}
			if releasePath != "" {
				if rel, err = release.LoadRelease(releasePath); err != nil {
					return err
				}
			}
			run := &release.Run{
				Back: back, DryRun: dryRun, Timeout: timeout, Poll: 5 * time.Second, Out: cmd.OutOrStdout(),
				RollbackCommand: func(before string) string {
					return fmt.Sprintf("rlarkctl release apply -e %s --to %s --back", environmentPath, before)
				},
			}
			if run.Site, err = environment.Open(cmd.Context()); err != nil {
				return err
			}
			run.Site.VerifyStationOperator = func(ctx context.Context) error {
				return stationoperator.VerifyMembers(ctx, run.Site.Management, run.Site.Core)
			}
			if toPath != "" {
				err = run.DesireRecorded(toPath)
			} else {
				err = run.DesireRelease(cmd.Context(), rel, treePath)
			}
			if err != nil {
				return err
			}
			return run.Apply(cmd.Context())
		},
	}
	environmentFlag(cmd, &environmentPath)
	cmd.Flags().StringVarP(&releasePath, "release", "r", "", "A release file in place of the one the environment names (a release just built, astribot/release)")
	cmd.Flags().StringVar(&treePath, "tree", "", "git archive of the release's RLark commit, whose definitions (CRDs, management RBAC) the run applies")
	cmd.Flags().StringVar(&toPath, "to", "", "A state a run recorded before it changed anything: the run takes the site back to it")
	cmd.Flags().BoolVar(&back, "back", false, "Walk the stages in reverse (the server before the agents), as taking a release back does")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print what each stage would change and change nothing")
	cmd.Flags().DurationVar(&timeout, "timeout", 10*time.Minute, "How long a stage may take to settle (stages.yaml's timeoutFactor times this)")
	cmd.MarkFlagsMutuallyExclusive("to", "tree")
	cmd.MarkFlagsMutuallyExclusive("to", "release")
	return cmd
}

func stateCommand() *cobra.Command {
	var environmentPath string
	cmd := &cobra.Command{
		Use:   "state",
		Short: "Print what the site runs now, as a run records it before it changes anything.",
		Long: `Print the site's state as JSON, the form apply records before it changes anything and takes with --to.
Applying it with --to changes only what every release states besides its images (the cluster agent's shape), and
leaves whatever was put in place outside a release as it is.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			environment, _, err := release.LoadEnvironment(environmentPath)
			if err != nil {
				return err
			}
			site, err := environment.Open(cmd.Context())
			if err != nil {
				return err
			}
			state, err := site.Read(cmd.Context())
			if err != nil {
				return err
			}
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			return encoder.Encode(state)
		},
	}
	environmentFlag(cmd, &environmentPath)
	return cmd
}
