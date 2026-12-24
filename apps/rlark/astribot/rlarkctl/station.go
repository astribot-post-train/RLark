package rlarkctl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationmember"
	"github.com/rlinf/rlark/astribot/station/memberclient"
)

// stationCommand registers a cluster the Gateway did not make with the site's Station: one whose control plane the
// installer made by itself. A cluster made by "new cluster" is registered by the Gateway, with the
// same code (stationmember).
func stationCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "station", Short: "A member cluster of the site's Station."}
	var r memberRegistration
	register := &cobra.Command{
		Use:   "register",
		Short: "Register a member cluster with Station: its agents and how the management plane reaches its API.",
		Long: `Install Station's part into the member cluster (--member-kubeconfig, its administrator's) from the release's
tree (--tree: astribot/station/deploy), and store in kcp (--kubeconfig) how station-api and station-controller reach
its API: at the address the SiteNetwork's names give the name the administrator reaches it by. Run again, it changes
nothing that is as it should be.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := r.register(cmd.Context()); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s is a member of Station; its credentials are %s\n", r.Cluster, memberclient.SecretName(r.Cluster))
			return nil
		},
	}
	flags := register.Flags()
	flags.StringVar(&r.kubeconfig, "kubeconfig", "", "kcp, as an identity that writes Station's member credentials")
	flags.StringVar(&r.memberKubeconfig, "member-kubeconfig", "", "The member cluster's administrator")
	flags.StringVar(&r.tree, "tree", "", "The release's tree")
	flags.StringVar(&r.stationAPICAFile, "station-api-ca", "", "Station API's CA")
	flags.StringVar(&r.Cluster, "cluster", "", "The cluster's name")
	flags.StringVar(&r.StationAPIURL, "station-api-url", "", "Station API as the cluster's agents reach it (https://host:port)")
	flags.StringVar(&r.AgentImage, "agent-image", "", "The station agent's image")
	flags.StringVar(&r.WireguardImage, "wireguard-image", "", "The station wireguard image")
	flags.StringVar(&r.PullSecret, "pull-secret", "", "The image registry credential RLark delivers into station-system (ir-…)")
	requireFlags(register, "kubeconfig", "member-kubeconfig", "tree", "station-api-ca", "cluster", "station-api-url", "agent-image", "wireguard-image", "pull-secret")
	cmd.AddCommand(register)
	return cmd
}

// memberRegistration is a registration as its flags give it: the files that the rest of it is read from, by their paths.
type memberRegistration struct {
	stationmember.Registration
	kubeconfig, memberKubeconfig, tree, stationAPICAFile string
}

// register reads what the paths name and registers the member. Station reaches the member at the address the site's
// names give the name of its API, and so do the credentials.
func (r memberRegistration) register(ctx context.Context) error {
	memberConfig, err := clientcmd.BuildConfigFromFlags("", r.memberKubeconfig)
	if err != nil {
		return err
	}
	managementClient, managementDynamic, err := kubeconfigClients(r.kubeconfig)
	if err != nil {
		return err
	}
	if memberConfig.Host, r.APIName, err = release.ReachedAs(ctx, managementDynamic, memberConfig); err != nil {
		return err
	}
	memberConfig.TLSClientConfig.ServerName = r.APIName
	if r.StationAPICA, err = os.ReadFile(r.stationAPICAFile); err != nil {
		return err
	}
	if r.Manifests, err = stationManifests(r.tree); err != nil {
		return err
	}
	member, err := stationmember.New(memberConfig)
	if err != nil {
		return err
	}
	return stationmember.Register(ctx, member, managementClient, r.Registration)
}

// stationManifests reads what a member cluster is given from the release's tree.
func stationManifests(tree string) (stationmember.Manifests, error) {
	var manifests stationmember.Manifests
	for file, into := range map[string]*string{
		"member-rbac.yaml":                &manifests.MemberRBAC,
		"node-operation-member-rbac.yaml": &manifests.OperationRBAC,
		"station-agent.yaml":              &manifests.StationAgent,
	} {
		data, err := os.ReadFile(filepath.Join(tree, "astribot/station/deploy", file))
		if err != nil {
			return manifests, err
		}
		*into = string(data)
	}
	return manifests, nil
}
