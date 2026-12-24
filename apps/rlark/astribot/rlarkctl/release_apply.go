package rlarkctl

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/controlplane"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/membercredential"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/stationoperator"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"github.com/spf13/cobra"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// site reaches the environment as its file says, from the management machine.
func site(ctx context.Context, environment release.Environment) (*release.Site, error) {
	core, management, err := kubeconfigClients(environment.Management.Kubeconfig)
	if err != nil {
		return nil, err
	}
	// The Packages of Addons are published from the catalog the Gateway is given.
	addons.Catalog.SetDirectory(environment.AddonCatalog)
	plane, images, station := environment.ControlPlane, environment.Registry, environment.Station
	site := &release.Site{
		Environment: environment, Management: management, Core: core,
		Members: map[string]kubernetes.Interface{}, MemberDefinitions: map[string]dynamic.Interface{},
		Plane:                 controlplane.Compose{Project: plane.Project, File: plane.Compose, Env: plane.Env},
		VerifyStationOperator: func(ctx context.Context) error { return stationoperator.VerifyMembers(ctx, management, core) },
	}
	// The clusters are the management plane's, each by the release's credential for it.
	configs, delisted, err := membercredential.Configs(ctx, management, core)
	site.Delisted = delisted
	if err != nil {
		return nil, err
	}
	for name, config := range configs {
		if site.Members[name], site.MemberDefinitions[name], err = clients(config); err != nil {
			return nil, err
		}
	}
	// The registry the release is kept in, by the account the management plane holds for it, and the site's own.
	if site.Registry, err = registry.NewClient(ctx, images.Name, images.Source, core); err != nil {
		return nil, err
	}
	if site.SiteRegistry, err = registry.NewClient(ctx, images.Name, images.Site, core); err != nil {
		return nil, err
	}
	site.Station = &controlplane.StationServices{Dir: station.BootstrapDir, URL: station.BootstrapURL, Registry: site.Registry}
	return site, nil
}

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
			if run.Site, err = site(cmd.Context(), environment); err != nil {
				return err
			}
			if err := setDesired(cmd.Context(), run, environment, rel, toPath, treePath); err != nil {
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

// setDesired is where the run takes the site: a state recorded before (toPath), or the release over what is installed
// with, going forward, the definitions of the release's RLark tree.
func setDesired(
	ctx context.Context, run *release.Run, environment release.Environment, rel release.Release, toPath, treePath string,
) error {
	if toPath != "" {
		data, err := os.ReadFile(toPath)
		if err != nil {
			return err
		}
		run.Name = "to-" + strings.TrimSuffix(filepath.Base(toPath), ".json")
		if err := json.Unmarshal(data, &run.Desired); err != nil {
			return fmt.Errorf("%s: %w", toPath, err)
		}
		return nil
	}
	installed, err := run.Site.Installed(ctx)
	if err != nil {
		return err
	}
	run.Desired = environment.Desired(rel, installed)
	run.Images = environment.SiteImages(rel)
	run.Name = rel.Name
	if run.Back {
		return nil
	}
	tree, err := release.ReadTree(treePath)
	if err != nil {
		return err
	}
	if tree.Commit != rel.Source.RLark {
		return fmt.Errorf("%s is the tree of %s; release %s is built from %s", treePath, tree.Commit, rel.Name, rel.Source.RLark)
	}
	run.Tree = &tree
	run.Desired.Compose = environment.Compose(tree, rel)
	run.Desired.Record, err = release.CurrentRelease(environment, rel, tree)
	return err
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
			site, err := site(cmd.Context(), environment)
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
