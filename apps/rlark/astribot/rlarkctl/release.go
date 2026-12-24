package rlarkctl

import (
	"fmt"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/spf13/cobra"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// releaseCommand is what makes a release and brings an environment to it.
func releaseCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "release", Short: "Make a release and bring an environment to it."}
	cmd.AddCommand(applyCommand(), stateCommand(), candidateCommand(), sourceCommand(), copyCommand(), archiveCommand(),
		credentialCommand(), kubectlCommand(), stationOperatorReleaseCommand())
	return cmd
}

func candidateCommand() *cobra.Command {
	var basePath, treePath, name, fleet string
	var images []string
	cmd := &cobra.Command{
		Use: "candidate",
		Short: "Write the release of a tree: a base release with what the tree pins, the images built from it " +
			"and its Addon versions.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeCandidate(cmd, basePath, treePath, name, fleet, images)
		},
	}
	cmd.Flags().StringVar(&basePath, "base", "", "The release the candidate is made from (the live environment's)")
	cmd.Flags().StringVar(&treePath, "tree", "", "git archive of the candidate's RLark commit")
	cmd.Flags().StringVar(&name, "name", "", "The candidate's name; it is written as <name>.yaml beside the base")
	cmd.Flags().StringVar(&fleet, "fleet", "", "The Fleet commit the candidate's Fleet images are built from")
	cmd.Flags().StringArrayVar(&images, "image", nil, "<component>=<image by digest>, built from the candidate's commits")
	requireFlags(cmd, "base", "tree", "name")
	return cmd
}

// writeCandidate writes the release of a tree beside its base and prints its path; images are <component>=<image>.
func writeCandidate(cmd *cobra.Command, basePath, treePath, name, fleet string, images []string) error {
	base, err := release.LoadRelease(basePath)
	if err != nil {
		return err
	}
	tree, err := release.ReadTree(treePath)
	if err != nil {
		return err
	}
	built := map[string]string{}
	for _, image := range images {
		component, reference, _ := strings.Cut(image, "=")
		built[component] = reference
	}
	candidate, err := release.Candidate(base, tree, name, fleet, built)
	if err != nil {
		return err
	}
	path, err := candidate.Write()
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), path)
	return nil
}

// managementClients are the environment file's and its management plane's clients.
func managementClients(environmentPath string) (release.Environment, kubernetes.Interface, dynamic.Interface, error) {
	environment, _, err := release.LoadEnvironment(environmentPath)
	if err != nil {
		return environment, nil, nil, err
	}
	core, dynamicClient, err := release.KubeconfigClients(environment.Management.Kubeconfig)
	return environment, core, dynamicClient, err
}

// environmentFlag defines the flag that names the environment, which every command with it needs.
func environmentFlag(cmd *cobra.Command, path *string) {
	cmd.Flags().StringVarP(path, "environment", "e", "", "The environment file (astribot/release/environments/<name>.yaml)")
	requireFlags(cmd, "environment")
}

func requireFlags(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		_ = cmd.MarkFlagRequired(name)
	}
}
