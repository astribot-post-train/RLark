package containernode

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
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
	containerdimages "github.com/containerd/containerd/images"
	"github.com/containerd/containerd/remotes"
	"github.com/containerd/containerd/remotes/docker"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"golang.org/x/sync/singleflight"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

// pullIdle is how long a registry may stay silent in a pull. A connection that
// stays open without a byte would otherwise hold every pod of the image, which
// all wait for the one download; the pods' back-off tries again.
var pullIdle = 3 * time.Minute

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

// unpack applies the layers of the linux/amd64 manifest in order into a
// partial directory and renames it into place, so a cached image is always
// complete; a crash leaves only the partial directory, removed on the next try.
func (i *images) unpack(ctx context.Context, fetcher remotes.Fetcher, desc ocispec.Descriptor) (image, error) {
	manifestDesc := desc
	if containerdimages.IsIndexType(desc.MediaType) {
		var index ocispec.Index
		if err := fetchJSON(ctx, fetcher, desc, &index); err != nil {
			return image{}, err
		}
		n := slices.IndexFunc(index.Manifests, func(m ocispec.Descriptor) bool {
			return m.Platform != nil && m.Platform.OS == "linux" && m.Platform.Architecture == "amd64"
		})
		if n < 0 {
			return image{}, fmt.Errorf("%s has no linux/amd64 image", desc.Digest)
		}
		manifestDesc = index.Manifests[n]
	}
	var manifest ocispec.Manifest
	if err := fetchJSON(ctx, fetcher, manifestDesc, &manifest); err != nil {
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
	// Like tar, keep the layer's owners only when running as root (always in
	// production); otherwise every chown would fail.
	var options []archive.ApplyOpt
	if os.Geteuid() != 0 {
		options = append(options, archive.WithNoSameOwner())
	}
	for _, layer := range manifest.Layers {
		blob, err := fetchBlob(ctx, fetcher, layer)
		if err != nil {
			return image{}, err
		}
		verifier := layer.Digest.Verifier()
		compressed := io.TeeReader(blob, verifier)
		stream, err := compression.DecompressStream(compressed)
		if err == nil {
			_, err = archive.Apply(ctx, root, stream, options...)
			stream.Close()
		}
		if err == nil {
			_, err = io.Copy(io.Discard, compressed) // the verifier needs every byte
		}
		if blob.ctx.Err() != nil {
			err = context.Cause(blob.ctx) // not what the decompressor made of the end
		}
		blob.Close()
		if err != nil {
			return image{}, fmt.Errorf("layer %s: %w", layer.Digest, err)
		}
		if !verifier.Verified() {
			return image{}, fmt.Errorf("layer %s: digest mismatch", layer.Digest)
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

// download is a blob whose Read fails when no byte arrives for pullIdle.
type download struct {
	io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
}

func fetchBlob(ctx context.Context, fetcher remotes.Fetcher, desc ocispec.Descriptor) (download, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	body, err := fetcher.Fetch(ctx, desc)
	if err != nil {
		cancel(nil)
		return download{}, err
	}
	return download{body, ctx, cancel}, nil
}

func (d download) Read(p []byte) (int, error) {
	idle := time.AfterFunc(pullIdle, func() { d.cancel(fmt.Errorf("the registry sent nothing for %s", pullIdle)) })
	defer idle.Stop()
	n, err := d.ReadCloser.Read(p)
	if d.ctx.Err() != nil {
		err = context.Cause(d.ctx)
	}
	return n, err
}

func (d download) Close() error {
	defer d.cancel(nil)
	return d.ReadCloser.Close()
}

func fetchJSON(ctx context.Context, fetcher remotes.Fetcher, desc ocispec.Descriptor, v any) error {
	blob, err := fetchBlob(ctx, fetcher, desc)
	if err != nil {
		return err
	}
	defer blob.Close()
	data, err := io.ReadAll(blob)
	if err != nil {
		return err
	}
	if desc.Digest.Algorithm().FromBytes(data) != desc.Digest {
		return fmt.Errorf("%s: digest mismatch", desc.Digest)
	}
	return json.Unmarshal(data, v)
}

// resolver talks to each registry with the pod's imagePullSecrets
// (kubernetes.io/dockerconfigjson) and trusts the system CAs plus the CA
// Config.RegistryCAs names for that registry (site registries use their own CA).
func (i *images) resolver(ctx context.Context, pod *corev1.Pod) (remotes.Resolver, error) {
	auths := map[string][2]string{} // registry host:port -> username, password
	for _, ref := range pod.Spec.ImagePullSecrets {
		secret, err := i.client.CoreV1().Secrets(pod.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("image pull secret %s: %w", ref.Name, err)
		}
		var config struct {
			Auths map[string]struct{ Username, Password, Auth string } `json:"auths"`
		}
		if err := json.Unmarshal(secret.Data[corev1.DockerConfigJsonKey], &config); err != nil {
			return nil, fmt.Errorf("image pull secret %s: %w", ref.Name, err)
		}
		for key, auth := range config.Auths {
			if decoded, err := base64.StdEncoding.DecodeString(auth.Auth); err == nil && auth.Auth != "" {
				auth.Username, auth.Password, _ = strings.Cut(string(decoded), ":")
			}
			host, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(key, "https://"), "http://"), "/")
			auths[host] = [2]string{auth.Username, auth.Password}
		}
	}
	hosts := func(host string) ([]docker.RegistryHost, error) {
		pool, err := x509.SystemCertPool()
		if err != nil {
			return nil, err
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		if file := i.cfg.RegistryCAs[host]; file != "" {
			pem, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			pool.AppendCertsFromPEM(pem)
			// A site registry is the cluster's own and is reached directly, as
			// its nodes' runtime does; the host platform's proxy cannot reach it.
			transport.Proxy = nil
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool}
		transport.ResponseHeaderTimeout = pullIdle
		client := &http.Client{Transport: transport}
		creds := func(host string) (string, string, error) { return auths[host][0], auths[host][1], nil }
		authorizer := docker.NewDockerAuthorizer(docker.WithAuthClient(client), docker.WithAuthCreds(creds))
		return docker.ConfigureDefaultRegistries(docker.WithClient(client), docker.WithAuthorizer(authorizer))(host)
	}
	return docker.NewResolver(docker.ResolverOptions{Hosts: hosts}), nil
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
