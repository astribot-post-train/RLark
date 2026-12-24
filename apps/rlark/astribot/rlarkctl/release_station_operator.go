package rlarkctl

import (
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/stationoperator"
	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"
)

func stationOperatorReleaseCommand() *cobra.Command {
	var environmentPath, treePath, cluster, kubeconfig string
	root := &cobra.Command{Use: "station-operator", Short: "Prepare scoped identities for an Astribot station operator release"}
	root.PersistentFlags().StringVarP(&environmentPath, "environment", "e", "", "Release environment")
	_ = root.MarkPersistentFlagRequired("environment")
	management := &cobra.Command{
		Use: "management", Short: "Apply the scoped KCP accounts and permissions without enabling IAM admission", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			tree, err := release.ReadTree(treePath)
			if err != nil {
				return err
			}
			_, _, definitions, err := managementClients(environmentPath)
			if err != nil {
				return err
			}
			return stationoperator.BootstrapManagement(cmd.Context(), definitions, tree)
		},
	}
	member := &cobra.Command{
		Use: "member", Short: "Install and verify a member's admission policy before publishing scoped credentials", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			tree, err := release.ReadTree(treePath)
			if err != nil {
				return err
			}
			_, management, inventory, err := managementClients(environmentPath)
			if err != nil {
				return err
			}
			admin, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
			if err != nil {
				return err
			}
			if err := stationoperator.BootstrapMember(cmd.Context(), inventory, management, cluster, admin, tree); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "cluster %s: station admission and dedicated credentials verified\n", cluster)
			return err
		},
	}
	// The scope reads no tree: only management and member write from one.
	for _, cmd := range []*cobra.Command{management, member} {
		cmd.Flags().StringVar(&treePath, "tree", "", "git archive of the release candidate")
		_ = cmd.MarkFlagRequired("tree")
	}
	member.Flags().StringVar(&cluster, "cluster", "", "Registered member cluster ID")
	member.Flags().StringVar(&kubeconfig, "kubeconfig", "", "Member administrator kubeconfig with impersonation permission")
	_ = member.MarkFlagRequired("cluster")
	_ = member.MarkFlagRequired("kubeconfig")
	var selected []string
	var all bool
	scope := &cobra.Command{
		Use: "scope", Short: "Create the shared station operator member scope", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, core, inventory, err := managementClients(environmentPath)
			if err != nil {
				return err
			}
			return stationoperator.SetScope(cmd.Context(), inventory, core, all, selected)
		},
	}
	scope.Flags().StringArrayVar(&selected, "member", nil, "Active member cluster ID for a canary (repeatable)")
	scope.Flags().BoolVar(&all, "all", false, "Enable the scope for all active members")
	root.AddCommand(management, member, scope)
	return root
}
