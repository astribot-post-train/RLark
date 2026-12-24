package rlarkctl

import (
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/stationoperator"
	"github.com/spf13/cobra"
)

func stationOperatorReleaseCommand() *cobra.Command {
	root := &cobra.Command{Use: "station-operator", Short: "Prepare scoped identities for an Astribot station operator release"}
	root.AddCommand(stationOperatorManagement(), stationOperatorMember(), stationOperatorScope())
	return root
}

func stationOperatorManagement() *cobra.Command {
	var environmentPath, treePath string
	cmd := &cobra.Command{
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
	environmentFlag(cmd, &environmentPath)
	cmd.Flags().StringVar(&treePath, "tree", "", "git archive of the release candidate")
	requireFlags(cmd, "tree")
	return cmd
}

func stationOperatorMember() *cobra.Command {
	var member memberInstall
	cmd := &cobra.Command{
		Use: "member", Short: "Install and verify a member's admission policy before publishing scoped credentials", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opened, err := member.open()
			if err != nil {
				return err
			}
			err = stationoperator.BootstrapMember(
				cmd.Context(), opened.management, opened.core, member.cluster, opened.administrator, opened.tree)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "cluster %s: station admission and dedicated credentials verified\n", member.cluster)
			return err
		},
	}
	environmentFlag(cmd, &member.environment)
	cmd.Flags().StringVar(&member.tree, "tree", "", "git archive of the release candidate")
	cmd.Flags().StringVar(&member.cluster, "cluster", "", "Registered member cluster ID")
	cmd.Flags().StringVar(&member.kubeconfig, "kubeconfig", "", "Member administrator kubeconfig with impersonation permission")
	requireFlags(cmd, "tree", "cluster", "kubeconfig")
	return cmd
}

// stationOperatorScope reads no tree: only management and member write from one.
func stationOperatorScope() *cobra.Command {
	var environmentPath string
	var selected []string
	var all bool
	cmd := &cobra.Command{
		Use: "scope", Short: "Create the shared station operator member scope", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, core, inventory, err := managementClients(environmentPath)
			if err != nil {
				return err
			}
			return stationoperator.SetScope(cmd.Context(), inventory, core, all, selected)
		},
	}
	environmentFlag(cmd, &environmentPath)
	cmd.Flags().StringArrayVar(&selected, "member", nil, "Active member cluster ID for a canary (repeatable)")
	cmd.Flags().BoolVar(&all, "all", false, "Enable the scope for all active members")
	return cmd
}
