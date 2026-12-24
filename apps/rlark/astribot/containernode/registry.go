package containernode

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	containerdimages "github.com/containerd/containerd/images"
	"github.com/containerd/containerd/remotes"
	"github.com/containerd/containerd/remotes/docker"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// pullIdle is how long a registry may stay silent in a pull. A connection that
// stays open without a byte would otherwise hold every pod of the image, which
// all wait for the one download; the pods' back-off tries again.
var pullIdle = 3 * time.Minute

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

// fetchManifest reads the manifest desc names, the linux/amd64 one of an index.
func fetchManifest(ctx context.Context, fetcher remotes.Fetcher, desc ocispec.Descriptor) (manifest ocispec.Manifest, err error) {
	if containerdimages.IsIndexType(desc.MediaType) {
		var index ocispec.Index
		if err := fetchJSON(ctx, fetcher, desc, &index); err != nil {
			return manifest, err
		}
		n := slices.IndexFunc(index.Manifests, func(m ocispec.Descriptor) bool {
			return m.Platform != nil && m.Platform.OS == "linux" && m.Platform.Architecture == "amd64"
		})
		if n < 0 {
			return manifest, fmt.Errorf("%s has no linux/amd64 image", desc.Digest)
		}
		desc = index.Manifests[n]
	}
	err = fetchJSON(ctx, fetcher, desc, &manifest)
	return manifest, err
}

// login is a user name and password.
type login struct{ username, password string }

// resolver talks to each registry with the pod's imagePullSecrets.
func (i *images) resolver(ctx context.Context, pod *corev1.Pod) (remotes.Resolver, error) {
	logins, err := i.pullLogins(ctx, pod)
	if err != nil {
		return nil, err
	}
	return docker.NewResolver(docker.ResolverOptions{Hosts: func(host string) ([]docker.RegistryHost, error) {
		client, err := i.registryClient(host)
		if err != nil {
			return nil, err
		}
		creds := func(host string) (string, string, error) { return logins[host].username, logins[host].password, nil }
		authorizer := docker.NewDockerAuthorizer(docker.WithAuthClient(client), docker.WithAuthCreds(creds))
		return docker.ConfigureDefaultRegistries(docker.WithClient(client), docker.WithAuthorizer(authorizer))(host)
	}}), nil
}

// pullLogins reads the pod's imagePullSecrets (kubernetes.io/dockerconfigjson) by registry host:port.
func (i *images) pullLogins(ctx context.Context, pod *corev1.Pod) (map[string]login, error) {
	logins := map[string]login{}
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
			logins[host] = login{auth.Username, auth.Password}
		}
	}
	return logins, nil
}

// registryClient trusts the system CAs plus the CA Config.RegistryCAs names
// for the registry (site registries use their own CA).
func (i *images) registryClient(host string) (*http.Client, error) {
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
	return &http.Client{Transport: transport}, nil
}
