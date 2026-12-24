// Package sha256hex is the SHA-256 digest, in hexadecimal, that the station's programs tell documents and files apart by.
package sha256hex

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

func Of(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// OfReader is the digest of all that reader gives, which is not held in memory.
func OfReader(reader io.Reader) (string, error) {
	sum := sha256.New()
	if _, err := io.Copy(sum, reader); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func OfFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	return OfReader(file)
}
