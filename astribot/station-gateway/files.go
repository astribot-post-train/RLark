package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// keyFile reads the node's private key, creating it if there is none.
func keyFile(path string) (wgtypes.Key, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return wgtypes.ParseKey(strings.TrimSpace(string(data)))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return wgtypes.Key{}, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return wgtypes.Key{}, err
	}
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		return key, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return keyFile(path)
	}
	if err != nil {
		return key, err
	}
	if _, err = f.WriteString(key.String() + "\n"); err == nil {
		err = f.Sync()
	}
	if err != nil {
		f.Close()
		_ = os.Remove(path)
		return key, err
	}
	return key, f.Close()
}

// publishIdentity lets the agent container enroll the public key. The file
// holds nothing secret.
func publishIdentity(path string, key wgtypes.Key) error {
	content, _ := json.Marshal(struct {
		PublicKey string `json:"publicKey"`
	}{key.PublicKey().String()})
	return replaceFile(path, bytes.NewReader(content), 0644)
}

// digest streams the file through the hash: the programs it is used on are
// megabytes, read every few seconds by the keeper and its readiness probe.
func digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// storeFile makes the file at path hold content, and says whether it was
// written: a file that holds it already is left as it is.
func storeFile(path string, content []byte, mode os.FileMode) (bool, error) {
	if had, err := os.ReadFile(path); err == nil && bytes.Equal(had, content) {
		return false, nil
	}
	err := replaceFile(path, bytes.NewReader(content), mode)
	return err == nil, err
}

// replaceFile puts what content reads at path in one rename. Content is
// streamed: a program copied this way is not held in memory, which the
// keeper's container limits (a machine of many cores and processes has
// little room left under them).
func replaceFile(path string, content io.Reader, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".station-gateway-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		_, err = io.Copy(f, content)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
