// Package digest is the hexadecimal SHA-256 by which our programs tell documents, codes and files apart.
package digest

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

func Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func Stream(reader io.Reader) (string, error) {
	sum := sha256.New()
	if _, err := io.Copy(sum, reader); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// File streams the file: installers are gigabytes.
func File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	return Stream(file)
}
