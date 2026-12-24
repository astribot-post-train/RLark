package rlarkctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/membercredential"
	"github.com/spf13/cobra"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func credentialCommand() *cobra.Command {
	var member memberInstall
	cmd := &cobra.Command{
		Use:   "credential",
		Short: "Give the release its credential for a member cluster the Gateway did not make.",
		Long: `Write into the member cluster what the release may do there (the tree's astribot/release/member-rbac.yaml: the
ServiceAccount rlark-system/rlark-release, its token, its roles), as the cluster's administrator (--kubeconfig), and
keep its token in the management plane, which the environment file reaches as the command's identity, as the cluster's
credential (rlark-release-member-credentials/release-<cluster>):
its server where the administrator reaches the API: at the address the SiteNetwork's names give the API's name
(cp.<…>.rlark.internal), where they declare it, verified as that name. The Gateway does the same for a cluster it makes.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			server, serverName, err := writeCredential(cmd.Context(), member)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "cluster %s: the release's credential is %s/%s, its server %s (verified as %q)\n",
				member.cluster, membercredential.Namespace, membercredential.SecretName(member.cluster), server, serverName)
			return nil
		},
	}
	environmentFlag(cmd, &member.environment)
	cmd.Flags().StringVar(&member.cluster, "cluster", "", "The member cluster, as the management plane names it")
	cmd.Flags().StringVar(&member.kubeconfig, "kubeconfig", "", "The member cluster's administrator kubeconfig")
	cmd.Flags().StringVar(&member.tree, "tree", "", "git archive of the RLark commit whose astribot/release/member-rbac.yaml is written")
	requireFlags(cmd, "cluster", "kubeconfig", "tree")
	return cmd
}

// memberInstall is what the release writes into a member cluster from, as flags name it: the environment file, the
// release's tree and the member with its administrator's kubeconfig.
type memberInstall struct{ environment, tree, cluster, kubeconfig string }

// openInstall is a memberInstall read: the tree, the management plane's clients and the member's administrator.
type openInstall struct {
	tree          release.Tree
	core          kubernetes.Interface
	management    dynamic.Interface
	administrator *rest.Config
}

func (m memberInstall) open() (opened openInstall, err error) {
	if opened.tree, err = release.ReadTree(m.tree); err != nil {
		return opened, err
	}
	if _, opened.core, opened.management, err = managementClients(m.environment); err != nil {
		return opened, err
	}
	opened.administrator, err = clientcmd.BuildConfigFromFlags("", m.kubeconfig)
	return opened, err
}

// writeCredential writes the release's credential for the member, and returns the member's server in it and the name the
// server is verified as.
func writeCredential(ctx context.Context, m memberInstall) (server, serverName string, err error) {
	opened, err := m.open()
	if err != nil {
		return "", "", err
	}
	member, memberDynamic, err := clients(opened.administrator)
	if err != nil {
		return "", "", err
	}
	server, serverName, err = membercredential.ReachedAs(ctx, opened.management, opened.administrator)
	if err != nil {
		return "", "", err
	}
	rbac := []byte(opened.tree.Files["release-member-rbac.yaml"])
	reached := membercredential.Member{Cluster: m.cluster, Client: member, Definitions: memberDynamic, Server: server, ServerName: serverName}
	err = membercredential.Issue(ctx, opened.core, reached, rbac)
	return server, serverName, err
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
			kubeconfig, err := membercredential.ReaderKubeconfig(cmd.Context(), core, cluster)
			if err != nil {
				return err
			}
			return runKubectl(cmd, kubeconfig, args)
		},
	}
	environmentFlag(cmd, &environmentPath)
	cmd.Flags().StringVar(&cluster, "cluster", "", "The member cluster, by its name in the management plane")
	requireFlags(cmd, "cluster")
	return cmd
}

// runKubectl runs kubectl with a kubeconfig that is in a file only while it runs.
func runKubectl(cmd *cobra.Command, kubeconfig []byte, args []string) error {
	// An interrupt ends kubectl and not this program, which has the reader's token to remove.
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	file, err := os.CreateTemp("", "rlark-reader-*.kubeconfig")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.Write(kubeconfig)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	kubectl := exec.CommandContext(ctx, "kubectl", append([]string{"--kubeconfig", file.Name()}, args...)...)
	kubectl.Stdin, kubectl.Stdout, kubectl.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	return kubectl.Run()
}
