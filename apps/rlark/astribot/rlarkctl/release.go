package rlarkctl

import (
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
