package controller

import (
	"archive/tar"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

//go:embed scripts/receive-installer.sh
var receiveInstallerScript string

// bundle is the installer to send and its digest; without its container
// images, nine tenths of it, for a machine that runs no containers. A release
// names BundleFile by the installer's digest, so a digest is computed once.
func (d *InstallerJoinDriver) bundle(withoutImages bool) (string, string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.digests == nil {
		d.digests = map[bool]string{}
	}
	file := d.BundleFile
	if withoutImages {
		file = filepath.Join(os.TempDir(), "installer-without-images.tar")
	}
	if digest := d.digests[withoutImages]; digest != "" {
		return file, digest, nil
	}
	bundle, err := os.Open(d.BundleFile)
	if err != nil {
		return "", "", fmt.Errorf("the installer: %w", err)
	}
	defer bundle.Close()
	sum := sha256.New()
	if !withoutImages {
		if _, err := io.Copy(sum, bundle); err != nil {
			return "", "", err
		}
	} else {
		small, err := os.Create(file)
		if err != nil {
			return "", "", err
		}
		defer small.Close()
		if err := withoutImagesOf(io.MultiWriter(small, sum), bundle); err != nil {
			return "", "", fmt.Errorf("take the images out of the installer: %w", err)
		}
	}
	d.digests[withoutImages] = hex.EncodeToString(sum.Sum(nil))
	return file, d.digests[withoutImages], nil
}

// withoutImagesOf copies the installer without the container images in it.
func withoutImagesOf(to io.Writer, from io.Reader) error {
	in, out := tar.NewReader(from), tar.NewWriter(to)
	for {
		header, err := in.Next()
		if err == io.EOF {
			return out.Close()
		}
		if err != nil {
			return err
		}
		if strings.HasPrefix(header.Name, "./images/") && header.Typeflag == tar.TypeReg {
			continue
		}
		if err := out.WriteHeader(header); err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			return err
		}
	}
}
