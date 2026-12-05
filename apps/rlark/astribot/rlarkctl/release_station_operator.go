package rlarkctl

import (
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"
)

func stationOperatorReleaseCommand() *cobra.Command {
	var environmentPath, treePath, cluster, kubeconfig string
	root := &cobra.Command{Use: "station-operator", Short: "Prepare scoped identities for an Astribot station operator release"}
	root.PersistentFlags().StringVarP(&environmentPath, "environment", "e", "", "Release environment")
	root.PersistentFlags().StringVar(&treePath, "tree", "", "git archive of the release candidate")
	for _, flag := range []string{"environment", "tree"} {
		_ = root.MarkPersistentFlagRequired(flag)
	}
	root.AddCommand(&cobra.Command{
		Use: "management", Short: "Apply the scoped KCP accounts and permissions without enabling IAM admission", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			environment, _, err := release.LoadEnvironment(environmentPath)
			if err != nil {
				return err
			}
			tree, err := release.ReadTree(treePath)
			if err != nil {
				return err
			}
			_, management, err := managementClients(environment)
			if err != nil {
				return err
			}
			return release.BootstrapStationOperatorManagement(cmd.Context(), management, tree)
		},
	})
	member := &cobra.Command{
		Use: "member", Short: "Install and verify a member's admission policy before publishing scoped credentials", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			environment, _, err := release.LoadEnvironment(environmentPath)
			if err != nil {
				return err
			}
			tree, err := release.ReadTree(treePath)
			if err != nil {
				return err
			}
			management, inventory, err := managementClients(environment)
			if err != nil {
				return err
			}
			admin, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
			if err != nil {
				return err
			}
			if err := release.BootstrapStationOperatorMember(cmd.Context(), inventory, management, cluster, admin, tree); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "cluster %s: station admission and dedicated credentials verified\n", cluster)
			return err
		},
	}
	member.Flags().StringVar(&cluster, "cluster", "", "Registered member cluster ID")
	member.Flags().StringVar(&kubeconfig, "kubeconfig", "", "Member administrator kubeconfig with impersonation permission")
	_ = member.MarkFlagRequired("cluster")
	_ = member.MarkFlagRequired("kubeconfig")
	root.AddCommand(member)
	var selected []string
	var all bool
	scope := &cobra.Command{
		Use: "scope", Short: "Create the shared station operator member scope", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			environment, _, err := release.LoadEnvironment(environmentPath)
			if err != nil {
				return err
			}
			core, inventory, err := managementClients(environment)
			if err != nil {
				return err
			}
			return release.SetStationOperatorScope(cmd.Context(), inventory, core, all, selected)
		},
	}
	scope.Flags().StringArrayVar(&selected, "member", nil, "Active member cluster ID for a canary (repeatable)")
	scope.Flags().BoolVar(&all, "all", false, "Enable the scope for all active members")
	root.AddCommand(scope)
	return root
}
