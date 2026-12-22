package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// The newest snapshot and the keys reach the named node whole, and nobody else; a stream that is cut is no snapshot.
func TestTheSnapshotIsForTheNamedNodeAlone(t *testing.T) {
	from, to := t.TempDir(), filepath.Join(t.TempDir(), "taken")
	for name, content := range map[string]string{"etcd-20200101-040000.db": "old", "etcd-20200102-040000.db": "new", "pki.tar": "keys"} {
		if err := os.WriteFile(filepath.Join(from, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	refused, sent := httptest.NewRecorder(), httptest.NewRecorder()
	if sendSnapshot(refused, "system:node:w2", "w1", from); refused.Code != http.StatusForbidden {
		t.Fatalf("another node was answered %d", refused.Code)
	}
	sendSnapshot(sent, "system:node:w1", "w1", from)
	// A tar entry is a header of 512 bytes and its content: one cut before the keys, one inside them.
	beforeKeys, insideKeys := bytes.Clone(sent.Body.Bytes()[:1024]), bytes.Clone(sent.Body.Bytes()[:1024+512+2])
	if err := unpackSnapshot(sent.Body, to); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(to); len(entries) != 2 || entries[0].Name() != "etcd-20200102-040000.db" || entries[1].Name() != "pki.tar" {
		t.Fatalf("taken: %v", entries)
	}
	if data, _ := os.ReadFile(filepath.Join(to, "etcd-20200102-040000.db")); string(data) != "new" {
		t.Fatalf("the snapshot holds %q", data)
	}
	for _, cut := range [][]byte{beforeKeys, insideKeys} {
		dir := t.TempDir()
		if err := unpackSnapshot(bytes.NewReader(cut), dir); err == nil {
			t.Fatal("a snapshot that was cut short was taken for a whole one")
		}
		if _, err := os.Stat(filepath.Join(dir, "pki.tar")); err == nil {
			t.Fatal("keys that were cut short lie where the next try looks for whole ones")
		}
	}
}
