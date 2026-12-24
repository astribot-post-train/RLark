package rlarkctl

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"
)

func credentialCommand() *cobra.Command {
	var environmentPath, cluster, kubeconfig, treePath string
	cmd := &cobra.Command{
		Use:   "credential",
		Short: "Give the release its credential for a member cluster the Gateway did not make.",
		Long: `Write into the member cluster what the release may do there (the tree's astribot/release/member-rbac.yaml: the
ServiceAccount rlark-system/rlark-release, its token, its roles), as the cluster's administrator (--kubeconfig), and
keep its token in the management plane as the cluster's credential (rlark-release-member-credentials/release-<cluster>):
its server where the administrator reaches the API: at the address the SiteNetwork's names give the API's name
(cp.<…>.rlark.internal), where they declare it, verified as that name. The Gateway does the same for a cluster it makes.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			tree, err := release.ReadTree(treePath)
			if err != nil {
				return err
			}
			_, managementCore, managementDynamic, err := managementClients(environmentPath)
			if err != nil {
				return err
			}
			administrator, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
			if err != nil {
				return err
			}
			member, memberDynamic, err := clients(administrator)
			if err != nil {
				return err
			}
			server, serverName, err := release.ReachedAs(cmd.Context(), managementDynamic, administrator)
			if err != nil {
				return err
			}
			cmd.SilenceUsage = true
			if err := release.IssueMemberCredential(cmd.Context(), member, memberDynamic, managementCore, cluster, server, serverName, []byte(tree.Files["release-member-rbac.yaml"]), ""); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "cluster %s: the release's credential is %s/%s, its server %s (verified as %q)\n", cluster, release.CredentialNamespace, release.CredentialName(cluster), server, serverName)
			return nil
		},
	}
	cmd.Flags().StringVarP(&environmentPath, "environment", "e", "", "The environment file: the management plane, as the command's identity")
	cmd.Flags().StringVar(&cluster, "cluster", "", "The member cluster, as the management plane names it")
	cmd.Flags().StringVar(&kubeconfig, "kubeconfig", "", "The member cluster's administrator kubeconfig")
	cmd.Flags().StringVar(&treePath, "tree", "", "git archive of the RLark commit whose astribot/release/member-rbac.yaml is written")
	for _, required := range []string{"environment", "cluster", "kubeconfig", "tree"} {
		_ = cmd.MarkFlagRequired(required)
	}
	return cmd
}

func kubectlCommand() *cobra.Command {
	var environmentPath, cluster string
	cmd := &cobra.Command{
		Use:   "kubectl --cluster CLUSTER -- ARGS...",
		Short: "Run kubectl in a member cluster as its reader: what the cluster runs, read, and nothing written.",
		Long: `Run kubectl with ARGS in a member cluster as the cluster's reader, rlark-system/rlark-reader
(astribot/release/member-rbac.yaml, which every release writes): Kubernetes' view of every namespace (workloads, their
logs and events, no Secret) and the cluster's nodes and storage. The release's credential in the management plane
reaches the cluster; the reader's token is read there and given to kubectl in a file of its own, removed when kubectl
ends. No administrator's kubeconfig is kept on the machine for it.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, core, _, err := managementClients(environmentPath)
			if err != nil {
				return err
			}
			kubeconfig, err := release.ReaderKubeconfig(cmd.Context(), core, cluster)
			if err != nil {
				return err
			}
			// An interrupt ends kubectl and not this program, which has the reader's token to remove.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			file, err := os.CreateTemp("", "rlark-reader-*.kubeconfig")
			if err != nil {
				return err
			}
			defer func() { _ = os.Remove(file.Name()) }()
			if _, err := file.Write(kubeconfig); err != nil {
				return err
			}
			if err := file.Close(); err != nil {
				return err
			}
			cmd.SilenceUsage = true
			kubectl := exec.CommandContext(ctx, "kubectl", append([]string{"--kubeconfig", file.Name()}, args...)...)
			kubectl.Stdin, kubectl.Stdout, kubectl.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
			return kubectl.Run()
		},
	}
	cmd.Flags().StringVarP(&environmentPath, "environment", "e", "", "The environment file (astribot/release/environments/<name>.yaml)")
	cmd.Flags().StringVar(&cluster, "cluster", "", "The member cluster, by its name in the management plane")
	_ = cmd.MarkFlagRequired("environment")
	_ = cmd.MarkFlagRequired("cluster")
	return cmd
}
