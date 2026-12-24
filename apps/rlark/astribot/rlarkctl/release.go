package rlarkctl

import (
	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/spf13/cobra"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// releaseCommand is what makes a release and brings an environment to it.
func releaseCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "release", Short: "Make a release and bring an environment to it."}
	cmd.AddCommand(applyCommand(), stateCommand(), candidateCommand(), sourceCommand(), copyCommand(), archiveCommand(),
		credentialCommand(), kubectlCommand(), stationOperatorReleaseCommand())
	quietAtWork(cmd)
	return cmd
}

// quietAtWork: what fails once a command runs is not a mistake in its command line, whose usage would hide it.
func quietAtWork(cmd *cobra.Command) {
	for _, below := range cmd.Commands() {
		quietAtWork(below)
	}
	if work := cmd.RunE; work != nil {
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			return work(cmd, args)
		}
	}
}

// clients are the typed and dynamic clients of a cluster.
func clients(config *rest.Config) (kubernetes.Interface, dynamic.Interface, error) {
	core, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, nil, err
	}
	dynamicClient, err := dynamic.NewForConfig(config)
	return core, dynamicClient, err
}

// managementClients are the environment file's and its management plane's clients.
func managementClients(environmentPath string) (release.Environment, kubernetes.Interface, dynamic.Interface, error) {
	environment, _, err := release.LoadEnvironment(environmentPath)
	if err != nil {
		return environment, nil, nil, err
	}
	core, dynamicClient, err := kubeconfigClients(environment.Management.Kubeconfig)
	return environment, core, dynamicClient, err
}

// kubeconfigClients are the clients of the cluster a kubeconfig reaches.
func kubeconfigClients(path string) (kubernetes.Interface, dynamic.Interface, error) {
	config, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		return nil, nil, err
	}
	return clients(config)
}

const environmentUsage = "The environment file (astribot/release/environments/<name>.yaml)"

func requireFlags(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		_ = cmd.MarkFlagRequired(name)
	}
}
