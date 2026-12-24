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
	cmd.AddCommand(applyCommand(), candidateCommand(), sourceCommand(), credentialCommand(), stationOperatorReleaseCommand(), copyCommand(), archiveCommand(), kubectlCommand(), stateCommand())
	return cmd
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
	core, dynamicClient, err := planeClients(environment)
	return environment, core, dynamicClient, err
}

// planeClients are the management plane's clients, as the environment's kubeconfig (the release's identity) reaches it.
func planeClients(environment release.Environment) (kubernetes.Interface, dynamic.Interface, error) {
	config, err := clientcmd.BuildConfigFromFlags("", environment.Management.Kubeconfig)
	if err != nil {
		return nil, nil, err
	}
	return clients(config)
}
