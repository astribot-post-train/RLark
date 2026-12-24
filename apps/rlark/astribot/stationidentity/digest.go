package stationidentity

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

// hexDigest is the SHA-256 of data in hexadecimal.
func hexDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// streamDigest is the hexDigest of all that reader gives.
func streamDigest(reader io.Reader) (string, error) {
	sum := sha256.New()
	if _, err := io.Copy(sum, reader); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func fileDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	return streamDigest(file)
}
