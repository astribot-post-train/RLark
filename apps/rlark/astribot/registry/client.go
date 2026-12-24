package registry

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Access is how this machine reaches a registry: its address, with its scheme; the CA an https:// one is trusted by
// (a file); and its account, an image registry credential of the management plane (ir-…), read there by the
// release's identity.
type Access struct {
	Address    string `json:"address"`
	CA         string `json:"ca,omitempty"`
	Credential string `json:"credential,omitempty"`
}

// Client is a registry as a release reaches it: the images it copies, the installers it reads, the trees it
// pushes.
type Client struct {
	// Name is the registry's name in image references; base where it is reached.
	Name string
	HTTP *http.Client
	base string
	auth string
}

var manifestTypes = strings.Join([]string{MediaTypeOCIIndex, MediaTypeDockerList, MediaTypeOCIManifest, MediaTypeDockerManifest}, ", ")

// NewClient reaches the registry name at access: its address, the CA it is trusted by, and its account, an
// image registry credential of the management plane (the Gateway keeps it as the Secret default/<id>-replication,
// credential.json), read there now by management (the release's identity) and kept in memory only.
func NewClient(ctx context.Context, name string, access Access, management kubernetes.Interface) (*Client, error) {
	// A request takes as long as its body does (a tree of megabytes over a site's slow uplink); the registry is to
	// answer within a minute of it.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = time.Minute
	client := &Client{Name: name, base: strings.TrimRight(access.Address, "/"), HTTP: &http.Client{Transport: transport}}
	if access.CA != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			return nil, err
		}
		ca, err := os.ReadFile(access.CA)
		if err != nil {
			return nil, fmt.Errorf("the registry's CA: %w", err)
		}
		pool.AppendCertsFromPEM(ca)
		transport.TLSClientConfig = &tls.Config{RootCAs: pool}
	}
	if access.Credential != "" {
		secret, err := management.CoreV1().Secrets("default").Get(ctx, access.Credential+"-replication", metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("the registry's credential %s: %w", access.Credential, err)
		}
		var credential struct{ Username, Password string }
		if err := json.Unmarshal(secret.Data["credential.json"], &credential); err != nil {
			return nil, fmt.Errorf("the registry's credential %s: %w", access.Credential, err)
		}
		client.auth = base64.StdEncoding.EncodeToString([]byte(credential.Username + ":" + credential.Password))
	}
	return client, nil
}

// do sends a request with the registry's account to target, a path of the registry or a location it answered with.
// An answer of another status than want is an error, with the answer, closed. headers are name, value pairs.
func (c *Client) do(ctx context.Context, method, target string, body io.Reader, size int64, want int, headers ...string) (*http.Response, error) {
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		target = c.base + target
	}
	request, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	request.ContentLength = size
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	if c.auth != "" {
		request.Header.Set("Authorization", "Basic "+c.auth)
	}
	response, err := c.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != want {
		_ = response.Body.Close()
		return response, fmt.Errorf("registry %s: %s %s: %s", c.Name, method, request.URL.Path, response.Status)
	}
	return response, nil
}

// HasManifest says whether repository has the manifest reference names.
func (c *Client) HasManifest(ctx context.Context, repository, reference string) (bool, error) {
	return c.has(ctx, "/v2/"+repository+"/manifests/"+reference)
}

// has says whether the registry holds the manifest or blob at path (a HEAD answered 200, not 404).
func (c *Client) has(ctx context.Context, path string) (bool, error) {
	response, err := c.do(ctx, http.MethodHead, path, nil, 0, http.StatusOK, "Accept", manifestTypes)
	switch {
	case err == nil:
		_ = response.Body.Close()
		return true, nil
	case response != nil && response.StatusCode == http.StatusNotFound:
		return false, nil
	}
	return false, err
}

// StoredManifest is a manifest as the registry holds it: its bytes, by their digest, and what they say.
type StoredManifest struct {
	Digest, MediaType string
	Data              []byte
	Manifest          Manifest
}

// ReadManifest is repository's manifest by reference; one asked for by its digest is that digest's.
func (c *Client) ReadManifest(ctx context.Context, repository, reference string) (StoredManifest, error) {
	expected := ""
	if strings.HasPrefix(reference, "sha256:") {
		expected = reference
	}
	read := func(ctx context.Context, path string) (*http.Response, error) {
		return c.do(ctx, http.MethodGet, path, nil, 0, http.StatusOK, "Accept", manifestTypes)
	}
	data, mediaType, digest, err := FetchManifest(ctx, read, repository, reference, expected)
	if err != nil {
		return StoredManifest{}, err
	}
	stored := StoredManifest{Digest: digest, MediaType: mediaType, Data: data}
	if err := json.Unmarshal(data, &stored.Manifest); err != nil {
		return StoredManifest{}, fmt.Errorf("%s@%s: %w", repository, reference, err)
	}
	return stored, nil
}

// Blob opens repository's blob.
func (c *Client) Blob(ctx context.Context, repository, digest string) (io.ReadCloser, error) {
	response, err := c.do(ctx, http.MethodGet, "/v2/"+repository+"/blobs/"+digest, nil, 0, http.StatusOK)
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

// putManifest writes a manifest under a digest or a tag.
func (c *Client) putManifest(ctx context.Context, repository, reference, mediaType string, data []byte) error {
	response, err := c.do(ctx, http.MethodPut, "/v2/"+repository+"/manifests/"+reference, bytes.NewReader(data), int64(len(data)), http.StatusCreated, "Content-Type", mediaType)
	if err == nil {
		_ = response.Body.Close()
	}
	return err
}
