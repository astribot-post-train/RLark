package rlarkctl

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/spf13/cobra"
	"k8s.io/client-go/kubernetes"
)

// registryAccess is a registry as flags name it: where this machine reaches it, the CA it is trusted by and the image
// registry credential of the management plane whose account it takes, read by the identity of a kubeconfig.
type registryAccess struct {
	registry.Access
	management string
}

func (a *registryAccess) flags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&a.Address, "registry-address", "", "Where this machine reaches the registry (http://… or https://…)")
	cmd.Flags().StringVar(&a.CA, "registry-ca", "", "The CA it is trusted by")
	cmd.Flags().StringVar(&a.Credential, "registry-credential", "",
		"The image registry credential of the management plane (ir-…) whose account it takes")
	cmd.Flags().StringVar(&a.management, "management-kubeconfig", "",
		"With --registry-credential: the kubeconfig of the identity that reads it (the release's)")
	requireFlags(cmd, "registry-address")
	cmd.MarkFlagsRequiredTogether("registry-credential", "management-kubeconfig")
}

func (a *registryAccess) client(ctx context.Context) (*registry.Client, error) {
	var core kubernetes.Interface
	if a.Credential != "" {
		var err error
		if core, _, err = release.KubeconfigClients(a.management); err != nil {
			return nil, err
		}
	}
	return registry.NewClient(ctx, "", a.Access, core)
}

func sourceCommand() *cobra.Command {
	var access registryAccess
	var repository, branch string
	push := &cobra.Command{
		Use:   "push",
		Short: "Push the tree of a branch's head (a git archive of the commit, on standard input) to the registry.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			archive, err := io.ReadAll(cmd.InOrStdin())
			if err != nil {
				return err
			}
			client, err := access.client(cmd.Context())
			if err != nil {
				return err
			}
			commit, err := client.PushSource(cmd.Context(), repository, branch, archive)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "pushed %s:%s (%s, %d bytes)\n", repository, commit, branch, len(archive))
			return nil
		},
	}
	access.flags(push)
	push.Flags().StringVar(&repository, "repository", "", "The repository the trees go to (fleet/source)")
	push.Flags().StringVar(&branch, "branch", "", "The branch whose head the tree is")
	requireFlags(push, "repository", "branch")
	cmd := &cobra.Command{
		Use:   "source",
		Short: "The trees pushed for a build Job (Fleet's): a commit's tree as an artifact of the registry, tagged by the commit.",
	}
	cmd.AddCommand(push)
	return cmd
}

func copyCommand() *cobra.Command {
	var environmentPath, to string
	cmd := &cobra.Command{
		Use:   "copy -e ENVIRONMENT --to source|site IMAGE...",
		Short: "Copy images from one of the environment's registries into the other and print each by its digest.",
		Long: `Copy each IMAGE (REPOSITORY@sha256:… or REPOSITORY:TAG, the registry's name before it or not) from one of the
environment's registries (registry.source, registry.site) into the other, as the management machine reaches them:
the manifests and layers the other lacks, streamed; an image it holds by the digest is not sent again, an image by
its tag is tagged so there too. The images of a release built into the site's registry go to the source (--to
source), which the clusters that do not pull from the site's read; an image built elsewhere comes by its tag the
other way (--to site), which finds its digest.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, images []string) error {
			return copyImages(cmd, environmentPath, to, images)
		},
	}
	environmentFlag(cmd, &environmentPath)
	cmd.Flags().StringVar(&to, "to", "", "The registry the images go into: source or site")
	requireFlags(cmd, "to")
	return cmd
}

// copyImages copies images into the environment's registry to (source or site) out of the other, and prints each by its
// digest.
func copyImages(cmd *cobra.Command, environmentPath, to string, images []string) error {
	if to != "source" && to != "site" {
		return fmt.Errorf("--to is source or site, not %q", to)
	}
	environment, core, _, err := managementClients(environmentPath)
	if err != nil {
		return err
	}
	name := environment.Registry.Name
	from, err := registry.NewClient(cmd.Context(), name, environment.Registry.Source, core)
	if err != nil {
		return err
	}
	into, err := registry.NewClient(cmd.Context(), name, environment.Registry.Site, core)
	if err != nil {
		return err
	}
	if to == "source" {
		from, into = into, from
	}
	for _, image := range images {
		repository, reference, tag := parseImage(strings.TrimPrefix(image, name+"/"))
		digest, err := from.Copy(cmd.Context(), into, repository, reference, repository, tag)
		if err != nil {
			return fmt.Errorf("%s: %w", image, err)
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s/%s@%s\n", name, repository, digest)
	}
	return nil
}

// parseImage splits REPOSITORY@DIGEST or REPOSITORY:TAG: reference is the one it has, tag is empty for a digest.
func parseImage(image string) (repository, reference, tag string) {
	repository, digest, byDigest := strings.Cut(image, "@")
	if at := strings.LastIndex(repository, ":"); !byDigest && at > strings.LastIndex(repository, "/") {
		return repository[:at], repository[at+1:], repository[at+1:]
	}
	return repository, digest, ""
}

func archiveCommand() *cobra.Command {
	var source registryAccess
	var treePath, platform, output string
	cmd := &cobra.Command{
		Use:   "archive --tree TREE --platform OS/ARCH --output FILE",
		Short: "Write the images every node has from its installer (the tree's pinned.yaml installer) as an archive a node imports.",
		Long: `Write, as an OCI image layout in a tar, the images of the platform that the tree's astribot/release/pinned.yaml names
under installer, each by the name a Pod runs it by (registry name, repository and digest): the installer of the tree
carries one archive per platform (Dockerfile.installer), and a node it makes imports its platform's, so it has them
before it pulls anything. An image that is not of the platform is not in the archive; the ones that are are printed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeArchive(cmd, source, treePath, platform, output)
		},
	}
	source.flags(cmd)
	cmd.Flags().StringVar(&treePath, "tree", "", "git archive of the RLark commit whose installer it is")
	cmd.Flags().StringVar(&platform, "platform", "", "The nodes' platform (linux/amd64, linux/arm64)")
	cmd.Flags().StringVar(&output, "output", "", "The archive to write")
	requireFlags(cmd, "tree", "platform", "output")
	return cmd
}

// writeArchive writes the platform's images of the tree's installer to the file output and prints them.
func writeArchive(cmd *cobra.Command, source registryAccess, treePath, platform, output string) error {
	tree, err := release.ReadTree(treePath)
	if err != nil {
		return err
	}
	client, err := source.client(cmd.Context())
	if err != nil {
		return err
	}
	var images, held []string
	for _, component := range tree.Pinned.Installer {
		images = append(images, tree.Pinned.Images[component])
	}
	file, err := os.Create(output)
	if err != nil {
		return err
	}
	err = writeWhole(cmd.Context(), file, func(ctx context.Context) error {
		held, err = client.Archive(ctx, file, images, platform)
		return err
	})
	if err != nil {
		return err
	}
	for _, image := range held {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), image)
	}
	return nil
}
