package stationidentity

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

// HexDigest is the SHA-256 of data in hexadecimal.
func HexDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// StreamDigest is the HexDigest of all that reader gives.
func StreamDigest(reader io.Reader) (string, error) {
	sum := sha256.New()
	if _, err := io.Copy(sum, reader); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// FileDigest is the HexDigest of the file at path.
func FileDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	return StreamDigest(file)
}
