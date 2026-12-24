package rlarkctl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/spf13/cobra"
	"k8s.io/client-go/kubernetes"
)

func candidateCommand() *cobra.Command {
	var basePath, treePath, name, fleet string
	var images []string
	cmd := &cobra.Command{
		Use:   "candidate",
		Short: "Write the release of a tree: a base release with what the tree pins, the images built from it and its Addon versions.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			built := map[string]string{}
			for _, image := range images {
				component, reference, _ := strings.Cut(image, "=")
				built[component] = reference
			}
			path, err := writeCandidate(basePath, treePath, name, fleet, built)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), path)
			return nil
		},
	}
	cmd.Flags().StringVar(&basePath, "base", "", "The release the candidate is made from (the live environment's)")
	cmd.Flags().StringVar(&treePath, "tree", "", "git archive of the candidate's RLark commit")
	cmd.Flags().StringVar(&name, "name", "", "The candidate's name; it is written as <name>.yaml beside the base")
	cmd.Flags().StringVar(&fleet, "fleet", "", "The Fleet commit the candidate's Fleet images are built from")
	cmd.Flags().StringArrayVar(&images, "image", nil, "<component>=<image by digest>, built from the candidate's commits")
	requireFlags(cmd, "base", "tree", "name")
	return cmd
}

// writeCandidate writes the release of a tree beside its base and returns its path.
func writeCandidate(basePath, treePath, name, fleet string, built map[string]string) (string, error) {
	base, err := release.LoadRelease(basePath)
	if err != nil {
		return "", err
	}
	tree, err := release.ReadTree(treePath)
	if err != nil {
		return "", err
	}
	candidate, err := release.Candidate(base, tree, name, fleet, built)
	if err != nil {
		return "", err
	}
	path, err := candidate.Write()
	if err != nil {
		return "", err
	}
	// Read back as apply reads it: every component by its digest, every image its Addons name.
	_, err = release.LoadRelease(path)
	return path, err
}

// registryAccess is a registry as flags name it: where this machine reaches it, the CA it is trusted by and the image
// registry credential of the management plane whose account it takes, read by the identity of a kubeconfig.
type registryAccess struct {
	release.RegistryAccess
	management string
}

func (a *registryAccess) flags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&a.Address, "registry-address", "", "Where this machine reaches the registry (http://… or https://…)")
	cmd.Flags().StringVar(&a.CA, "registry-ca", "", "The CA it is trusted by")
	cmd.Flags().StringVar(&a.Credential, "registry-credential", "", "The image registry credential of the management plane (ir-…) whose account it takes")
	cmd.Flags().StringVar(&a.management, "management-kubeconfig", "", "With --registry-credential: the kubeconfig of the identity that reads it (the release's)")
	requireFlags(cmd, "registry-address")
	cmd.MarkFlagsRequiredTogether("registry-credential", "management-kubeconfig")
}

func (a *registryAccess) client(ctx context.Context) (*release.RegistryClient, error) {
	var core kubernetes.Interface
	if a.Credential != "" {
		var err error
		if core, _, err = kubeconfigClients(a.management); err != nil {
			return nil, err
		}
	}
	return release.NewRegistryClient(ctx, "", a.RegistryAccess, core)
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
			if to != "source" && to != "site" {
				return fmt.Errorf("--to is source or site, not %q", to)
			}
			environment, core, _, err := managementClients(environmentPath)
			if err != nil {
				return err
			}
			name := environment.Registry.Name
			from, err := release.NewRegistryClient(cmd.Context(), name, environment.Registry.Source, core)
			if err != nil {
				return err
			}
			into, err := release.NewRegistryClient(cmd.Context(), name, environment.Registry.Site, core)
			if err != nil {
				return err
			}
			if to == "source" {
				from, into = into, from
			}
			return copyImages(cmd, from, into, name, images)
		},
	}
	cmd.Flags().StringVarP(&environmentPath, "environment", "e", "", "The environment file whose registries these are")
	cmd.Flags().StringVar(&to, "to", "", "The registry the images go into: source or site")
	requireFlags(cmd, "environment", "to")
	return cmd
}

// copyImages copies the images of the registry's name one by one and prints each by its digest.
func copyImages(cmd *cobra.Command, from, into *release.RegistryClient, name string, images []string) error {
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
			tree, err := release.ReadTree(treePath)
			if err != nil {
				return err
			}
			client, err := source.client(cmd.Context())
			if err != nil {
				return err
			}
			var images []string
			for _, component := range tree.Pinned.Installer {
				images = append(images, tree.Pinned.Images[component])
			}
			held, err := writeArchive(cmd.Context(), client, output, images, platform)
			if err != nil {
				return err
			}
			for _, image := range held {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), image)
			}
			return nil
		},
	}
	source.flags(cmd)
	cmd.Flags().StringVar(&treePath, "tree", "", "git archive of the RLark commit whose installer it is")
	cmd.Flags().StringVar(&platform, "platform", "", "The nodes' platform (linux/amd64, linux/arm64)")
	cmd.Flags().StringVar(&output, "output", "", "The archive to write")
	requireFlags(cmd, "tree", "platform", "output")
	return cmd
}

// writeArchive writes the platform's images to the file output and returns them. An interrupt ends the copy, and an
// unfinished archive is removed.
func writeArchive(ctx context.Context, client *release.RegistryClient, output string, images []string, platform string) ([]string, error) {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	file, err := os.Create(output)
	if err != nil {
		return nil, err
	}
	held, err := client.Archive(ctx, file, images, platform)
	if err = errors.Join(err, file.Close()); err != nil {
		_ = os.Remove(output)
	}
	return held, err
}
