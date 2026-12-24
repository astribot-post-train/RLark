package release

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
)

// installerVariable is the compose value that names the installer Station API serves and its controller sends: the
// artifact's reference, which is also where the file lies in the bootstrap directory. The site registry's CA is in an
// installer, so it is an environment's (installer), not a release's: one artifact (rlark/staging-artifact,
// <tag>.bundle.tar at its root, astribot/station/bootstrap/Dockerfile.installer) per site.
const installerVariable = "STATION_INSTALLER"

// controllerReadyURL is where the compose file has station-controller answer its probes.
const controllerReadyURL = "http://127.0.0.1:18081/readyz"

// controllerDocumentLevelURL is where station-controller, on its metrics address there, says the level of the documents
// it writes.
const controllerDocumentLevelURL = "http://127.0.0.1:18080/document-level"

// StationHost is Station's API and controller on the management machine, which the command runs on.
type StationHost interface {
	// Put lays down the installer the artifact holds, beside the earlier ones, and says its SHA-256.
	Put(ctx context.Context, artifact string) (sum string, err error)
	// Served is the SHA-256 of the installer Station API serves now.
	Served(ctx context.Context) (string, error)
	// Ready fails unless the service (station-api or station-controller) says it is ready.
	Ready(ctx context.Context, service string) error
	// DocumentLevel is the level of the documents the running station-controller writes; one that is not running, or
	// is of a build that does not say, is an error.
	DocumentLevel(ctx context.Context) (int32, error)
}

// StationServices is the StationHost of a site: Dir is the directory both services mount, URL Station API as a machine
// that joins reaches it, the CA it is verified with Dir/ca.crt.
type StationServices struct {
	Dir, URL string
	Registry *registry.Client
}

func (b *StationServices) Put(ctx context.Context, artifact string) (string, error) {
	target := filepath.Join(b.Dir, artifact)
	if sum, err := fileSum(target); err == nil {
		return sum, nil
	}
	repository, digest, _ := strings.Cut(strings.TrimPrefix(artifact, b.Registry.Name+"/"), "@")
	stored, err := b.Registry.ReadManifest(ctx, repository, digest)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", err
	}
	for _, layer := range stored.Manifest.Layers {
		sum, err := b.unpack(ctx, repository, layer.Digest, target)
		if err != nil || sum != "" {
			return sum, err
		}
	}
	return "", fmt.Errorf("installer %s holds no .bundle.tar", artifact)
}

// unpack writes the .bundle.tar a layer (gzip-compressed, or a tar as it is) holds, if it holds one, to target and says
// its SHA-256.
func (b *StationServices) unpack(ctx context.Context, repository, digest, target string) (string, error) {
	body, err := b.Registry.Blob(ctx, repository, digest)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()
	var layer io.Reader = bufio.NewReader(body)
	if magic, _ := layer.(*bufio.Reader).Peek(2); bytes.Equal(magic, []byte{0x1f, 0x8b}) {
		if layer, err = gzip.NewReader(layer); err != nil {
			return "", err
		}
	}
	archive := tar.NewReader(layer)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if header.Typeflag != tar.TypeReg || !strings.HasSuffix(header.Name, ".bundle.tar") {
			continue
		}
		temporary, err := os.CreateTemp(filepath.Dir(target), ".installer-*")
		if err != nil {
			return "", err
		}
		defer func() { _ = os.Remove(temporary.Name()) }()
		sum, err := sha256Of(io.TeeReader(archive, temporary))
		if closed := temporary.Close(); err == nil {
			err = closed
		}
		if err == nil {
			err = os.Rename(temporary.Name(), target)
		}
		return sum, err
	}
}

func (b *StationServices) Served(ctx context.Context) (string, error) {
	body, err := b.get(ctx, b.stationURL("/v1/bootstrap/bundle"))
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()
	return sha256Of(body)
}

func (b *StationServices) Ready(ctx context.Context, service string) error {
	url := controllerReadyURL
	if service == stationAPI {
		url = b.stationURL("/readyz")
	}
	body, err := b.get(ctx, url)
	if err != nil {
		return err
	}
	return body.Close()
}

func (b *StationServices) DocumentLevel(ctx context.Context) (int32, error) {
	body, err := b.get(ctx, controllerDocumentLevelURL)
	if err != nil {
		return 0, err
	}
	defer func() { _ = body.Close() }()
	var level int32
	_, err = fmt.Fscan(body, &level)
	return level, err
}

func (b *StationServices) stationURL(path string) string { return strings.TrimRight(b.URL, "/") + path }

// get reads a URL of Station's, Station API's verified with its CA.
func (b *StationServices) get(ctx context.Context, url string) (io.ReadCloser, error) {
	ca, err := os.ReadFile(filepath.Join(b.Dir, "ca.crt"))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	client := &http.Client{Timeout: 10 * time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		return nil, fmt.Errorf("%s answers %s", url, response.Status)
	}
	return response.Body, nil
}

func fileSum(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	return sha256Of(file)
}

func sha256Of(content io.Reader) (string, error) {
	hash := sha256.New()
	_, err := io.Copy(hash, content)
	return hex.EncodeToString(hash.Sum(nil)), err
}
