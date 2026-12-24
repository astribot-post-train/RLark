package rlarkctl

import (
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"
)

func stationOperatorReleaseCommand() *cobra.Command {
	var environmentPath string
	root := &cobra.Command{Use: "station-operator", Short: "Prepare scoped identities for an Astribot station operator release"}
	root.PersistentFlags().StringVarP(&environmentPath, "environment", "e", "", "Release environment")
	_ = root.MarkPersistentFlagRequired("environment")
	root.AddCommand(stationOperatorManagement(&environmentPath), stationOperatorMember(&environmentPath), stationOperatorScope(&environmentPath))
	return root
}

func stationOperatorManagement(environmentPath *string) *cobra.Command {
	var treePath string
	cmd := &cobra.Command{
		Use: "management", Short: "Apply the scoped KCP accounts and permissions without enabling IAM admission", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			tree, err := release.ReadTree(treePath)
			if err != nil {
				return err
			}
			_, _, definitions, err := managementClients(*environmentPath)
			if err != nil {
				return err
			}
			return release.BootstrapStationOperatorManagement(cmd.Context(), definitions, tree)
		},
	}
	cmd.Flags().StringVar(&treePath, "tree", "", "git archive of the release candidate")
	requireFlags(cmd, "tree")
	return cmd
}

func stationOperatorMember(environmentPath *string) *cobra.Command {
	var treePath, cluster, kubeconfig string
	cmd := &cobra.Command{
		Use: "member", Short: "Install and verify a member's admission policy before publishing scoped credentials", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			tree, err := release.ReadTree(treePath)
			if err != nil {
				return err
			}
			_, management, inventory, err := managementClients(*environmentPath)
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
	cmd.Flags().StringVar(&treePath, "tree", "", "git archive of the release candidate")
	cmd.Flags().StringVar(&cluster, "cluster", "", "Registered member cluster ID")
	cmd.Flags().StringVar(&kubeconfig, "kubeconfig", "", "Member administrator kubeconfig with impersonation permission")
	requireFlags(cmd, "tree", "cluster", "kubeconfig")
	return cmd
}

// stationOperatorScope reads no tree: only management and member write from one.
func stationOperatorScope(environmentPath *string) *cobra.Command {
	var selected []string
	var all bool
	cmd := &cobra.Command{
		Use: "scope", Short: "Create the shared station operator member scope", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, core, inventory, err := managementClients(*environmentPath)
			if err != nil {
				return err
			}
			return release.SetStationOperatorScope(cmd.Context(), inventory, core, all, selected)
		},
	}
	cmd.Flags().StringArrayVar(&selected, "member", nil, "Active member cluster ID for a canary (repeatable)")
	cmd.Flags().BoolVar(&all, "all", false, "Enable the scope for all active members")
	return cmd
}
