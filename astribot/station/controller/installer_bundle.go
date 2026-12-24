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
func (d *InstallerJoinDriver) bundle(withoutImages bool) (file, digest string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	file = d.BundleFile
	if withoutImages {
		file = filepath.Join(os.TempDir(), "installer-without-images.tar")
	}
	if digest = d.digests[withoutImages]; digest != "" {
		return file, digest, nil
	}
	if withoutImages {
		digest, err = writeWithoutImages(file, d.BundleFile)
	} else {
		digest, err = installerDigest(d.BundleFile)
	}
	if err != nil {
		return "", "", err
	}
	if d.digests == nil {
		d.digests = map[bool]string{}
	}
	d.digests[withoutImages] = digest
	return file, digest, nil
}

func installerDigest(installer string) (string, error) {
	bundle, err := os.Open(installer)
	if err != nil {
		return "", fmt.Errorf("the installer: %w", err)
	}
	defer bundle.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, bundle); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// writeWithoutImages writes the installer without its container images to file and answers that file's digest.
func writeWithoutImages(file, installer string) (string, error) {
	bundle, err := os.Open(installer)
	if err != nil {
		return "", fmt.Errorf("the installer: %w", err)
	}
	defer bundle.Close()
	small, err := os.Create(file)
	if err != nil {
		return "", err
	}
	defer small.Close()
	sum := sha256.New()
	if err := withoutImagesOf(io.MultiWriter(small, sum), bundle); err != nil {
		return "", fmt.Errorf("take the images out of the installer: %w", err)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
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
