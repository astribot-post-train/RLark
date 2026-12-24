package containernode

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/containerd/containerd/archive"
	"github.com/containerd/containerd/archive/compression"
	"github.com/containerd/containerd/remotes"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"golang.org/x/sync/singleflight"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
)

// image is an unpacked image: Root is the flattened rootfs shared by every
// container of the image (each container runs in a copy of it).
type image struct {
	Digest string
	Root   string
	Config ocispec.ImageConfig
}

// images pulls straight from the registries into <work>/images/<digest>: the
// machine has no container runtime, only directories proot uses as roots.
type images struct {
	cfg    Config
	client kubernetes.Interface
	flight singleflight.Group
	// mu is held for reading while a container is made from an image, and for writing while images are removed.
	mu sync.RWMutex
}

// The kubelet's defaults: when the disk is pruneAbove percent full, images go
// until it is pruneBelow percent full.
const pruneAbove, pruneBelow = 85, 80

func newImages(cfg Config, c *cluster) *images {
	// What an earlier agent was unpacking or removing when it ended.
	partial, _ := filepath.Glob(filepath.Join(cfg.WorkDirectory, "images", "*.partial"))
	for _, dir := range partial {
		os.RemoveAll(dir)
	}
	return &images{cfg: cfg, client: c.client}
}

// pull returns the image ref names, unpacked. The cache is keyed by the digest
// the reference resolves to, so IfNotPresent of a digest reference needs no
// registry at all, and Always only downloads when the digest changed.
func (i *images) pull(ctx context.Context, pod *corev1.Pod, ref string, policy corev1.PullPolicy) (image, error) {
	named, err := reference.ParseDockerRef(ref)
	if err != nil {
		return image{}, err
	}
	if d, ok := named.(reference.Digested); ok && policy != corev1.PullAlways {
		if img, err := i.cached(d.Digest()); err == nil {
			return img, nil
		}
	}
	if policy == corev1.PullNever {
		return image{}, fmt.Errorf("image %s is not present and the pull policy is Never", ref)
	}
	resolver, err := i.resolver(ctx, pod)
	if err != nil {
		return image{}, err
	}
	name, desc, err := resolver.Resolve(ctx, named.String())
	if err != nil {
		return image{}, err
	}
	fetcher, err := resolver.Fetcher(ctx, name)
	if err != nil {
		return image{}, err
	}
	// Containers of one Job start together on the same image: one download.
	// It outlives the pod that started it, which others may be waiting with;
	// each caller stops waiting when its own pod goes.
	pulled := i.flight.DoChan(desc.Digest.String(), func() (any, error) {
		if img, err := i.cached(desc.Digest); err == nil {
			return img, nil
		}
		return i.unpack(context.WithoutCancel(ctx), fetcher, desc)
	})
	select {
	case <-ctx.Done():
		return image{}, ctx.Err()
	case result := <-pulled:
		if result.Err != nil {
			return image{}, fmt.Errorf("pull %s: %w", ref, result.Err)
		}
		return result.Val.(image), nil
	}
}

func (i *images) cached(d digest.Digest) (image, error) {
	dir := filepath.Join(i.cfg.WorkDirectory, "images", d.Encoded())
	var config ocispec.ImageConfig
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err == nil {
		err = json.Unmarshal(data, &config)
	}
	if err == nil {
		err = os.Chtimes(dir, time.Time{}, time.Now()) // when it was last used, for prune
	}
	return image{Digest: d.String(), Root: filepath.Join(dir, "rootfs"), Config: config}, err
}

// diskUsed is how full the work directory's disk is, in percent.
func (i *images) diskUsed() (int, error) {
	var disk syscall.Statfs_t
	err := syscall.Statfs(i.cfg.WorkDirectory, &disk)
	return 100 - int(disk.Bavail*100/max(disk.Blocks, 1)), err
}

// prune removes the images no container of the node is of, the longest unused
// first, when the disk is too full. While a container is being made it leaves
// the cache alone: the next round is soon enough.
func (i *images) prune(inUse map[string]bool, diskUsed func() (int, error)) error {
	if used, err := diskUsed(); err != nil || used < pruneAbove || !i.mu.TryLock() {
		return err
	}
	defer i.mu.Unlock()
	configs, _ := filepath.Glob(filepath.Join(i.cfg.WorkDirectory, "images", "*", "config.json"))
	lastUsed := map[string]time.Time{}
	for _, config := range configs {
		dir := filepath.Dir(config)
		info, err := os.Stat(dir)
		if err != nil {
			return err
		}
		if !strings.HasSuffix(dir, ".partial") && !inUse[digest.NewDigestFromEncoded(digest.SHA256, filepath.Base(dir)).String()] {
			lastUsed[dir] = info.ModTime()
		}
	}
	for _, dir := range slices.SortedFunc(maps.Keys(lastUsed), func(a, b string) int { return lastUsed[a].Compare(lastUsed[b]) }) {
		if used, err := diskUsed(); err != nil || used <= pruneBelow {
			return err
		}
		// Renamed first: a cached image is always complete, also after a crash here.
		if err := os.Rename(dir, dir+".partial"); err != nil {
			return err
		}
		if err := os.RemoveAll(dir + ".partial"); err != nil {
			return err
		}
		slog.Info("image removed from the cache: the disk is full", "image", filepath.Base(dir), "last used", lastUsed[dir])
	}
	return nil
}

// unpack applies the image's layers in order into a partial directory and
// renames it into place, so a cached image is always complete; a crash leaves
// only the partial directory, removed on the next try.
func (i *images) unpack(ctx context.Context, fetcher remotes.Fetcher, desc ocispec.Descriptor) (image, error) {
	manifest, err := fetchManifest(ctx, fetcher, desc)
	if err != nil {
		return image{}, err
	}
	var config ocispec.Image
	if err := fetchJSON(ctx, fetcher, manifest.Config, &config); err != nil {
		return image{}, err
	}
	dir := filepath.Join(i.cfg.WorkDirectory, "images", desc.Digest.Encoded())
	partial := dir + ".partial"
	root := filepath.Join(partial, "rootfs")
	if err := os.RemoveAll(partial); err != nil {
		return image{}, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return image{}, err
	}
	for _, layer := range manifest.Layers {
		if err := applyLayer(ctx, fetcher, layer, root); err != nil {
			return image{}, err
		}
	}
	data, err := json.Marshal(config.Config)
	if err != nil {
		return image{}, err
	}
	if err := os.WriteFile(filepath.Join(partial, "config.json"), data, 0o644); err != nil {
		return image{}, err
	}
	if err := os.Rename(partial, dir); err != nil {
		return image{}, err
	}
	return i.cached(desc.Digest)
}

// applyLayer downloads one layer into root and checks its digest.
func applyLayer(ctx context.Context, fetcher remotes.Fetcher, layer ocispec.Descriptor, root string) error {
	blob, err := fetchBlob(ctx, fetcher, layer)
	if err != nil {
		return err
	}
	defer blob.Close()
	verifier := layer.Digest.Verifier()
	err = extract(ctx, io.TeeReader(blob, verifier), root)
	if blob.ctx.Err() != nil {
		err = context.Cause(blob.ctx) // not what the decompressor made of the end
	}
	if err != nil {
		return fmt.Errorf("layer %s: %w", layer.Digest, err)
	}
	if !verifier.Verified() {
		return fmt.Errorf("layer %s: digest mismatch", layer.Digest)
	}
	return nil
}

// extract applies a layer to root and reads it to its last byte, all of which its digest covers.
func extract(ctx context.Context, compressed io.Reader, root string) error {
	stream, err := compression.DecompressStream(compressed)
	if err != nil {
		return err
	}
	// Like tar, keep the layer's owners only when running as root (always in
	// production); otherwise every chown would fail.
	var options []archive.ApplyOpt
	if os.Geteuid() != 0 {
		options = append(options, archive.WithNoSameOwner())
	}
	_, err = archive.Apply(ctx, root, stream, options...)
	stream.Close() // before the rest is read here: the decompressor may be reading too
	if err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, compressed)
	return err
}

// copyRoot gives a container a fresh writable root, as a new container gets a
// fresh writable layer: reflinks where the filesystem has them, else a copy.
func (i *images) copyRoot(img image, dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	if out, err := exec.Command("cp", "-a", "--reflink=auto", img.Root, dir).CombinedOutput(); err != nil {
		return fmt.Errorf("copy %s: %w: %s", img.Root, err, out)
	}
	return nil
}
