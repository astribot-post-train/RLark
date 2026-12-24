package rlarkctl

import (
	"context"
	"fmt"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/stationoperator"
	"github.com/spf13/cobra"
)

// releaseRun is release apply as its flags give it: the run, and the files that say where and to what.
type releaseRun struct {
	release.Run
	environmentPath, releasePath, treePath, toPath string
}

func applyCommand() *cobra.Command {
	run := releaseRun{Run: release.Run{Poll: 5 * time.Second}}
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Bring an environment to its release, stage by stage, reading back each one; stop at the first that does not settle.",
		Long: `Bring an environment to the release its file names (or, with --to, to a state a run recorded before it
changed anything), walking the stages of stages.yaml in order: what differs, then the reading back of it and the
stage's checks, until they hold or the stage times out. It stops at the first stage that does not settle and prints
the command that takes the site back. --dry-run prints what each stage would change and does nothing.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			run.Out = cmd.OutOrStdout()
			return run.apply(cmd.Context())
		},
	}
	environmentFlag(cmd, &run.environmentPath)
	flags := cmd.Flags()
	flags.StringVarP(&run.releasePath, "release", "r", "",
		"A release file in place of the one the environment names (a release just built, astribot/release)")
	flags.StringVar(&run.treePath, "tree", "",
		"git archive of the release's RLark commit, whose definitions (CRDs, management RBAC) the run applies")
	flags.StringVar(&run.toPath, "to", "",
		"A state a run recorded before it changed anything: the run takes the site back to it")
	flags.BoolVar(&run.Back, "back", false,
		"Walk the stages in reverse (the server before the agents), as taking a release back does")
	flags.BoolVar(&run.DryRun, "dry-run", false, "Print what each stage would change and change nothing")
	flags.DurationVar(&run.Timeout, "timeout", 10*time.Minute,
		"How long a stage may take to settle (stages.yaml's timeoutFactor times this)")
	cmd.MarkFlagsMutuallyExclusive("to", "tree")
	cmd.MarkFlagsMutuallyExclusive("to", "release")
	return cmd
}

// apply opens the site and brings it to the release, or with toPath to the recorded state.
func (r *releaseRun) apply(ctx context.Context) error {
	environment, rel, err := release.LoadEnvironment(r.environmentPath)
	if err != nil {
		return err
	}
	if r.releasePath != "" {
		if rel, err = release.LoadRelease(r.releasePath); err != nil {
			return err
		}
	}
	r.RollbackCommand = func(before string) string {
		return fmt.Sprintf("rlarkctl release apply -e %s --to %s --back", r.environmentPath, before)
	}
	if r.Site, err = environment.Open(ctx); err != nil {
		return err
	}
	r.Site.VerifyStationOperator = func(ctx context.Context) error {
		return stationoperator.VerifyMembers(ctx, r.Site.Management, r.Site.Core)
	}
	if r.toPath != "" {
		err = r.DesireRecorded(r.toPath)
	} else {
		err = r.DesireRelease(ctx, rel, r.treePath)
	}
	if err != nil {
		return err
	}
	return r.Apply(ctx)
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
			return printValue(cmd.OutOrStdout(), state, "json")
		},
	}
	environmentFlag(cmd, &environmentPath)
	return cmd
}
