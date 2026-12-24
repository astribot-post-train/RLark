package sha256hex

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
)

func TestDigestOfTheRunningProgram(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	got, err := OfFile("/proc/self/exe")
	if sum := sha256.Sum256(content); err != nil || got != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest = %s, %v", got, err)
	}
}
