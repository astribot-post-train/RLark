package stationapi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

func TestSourceKeepsWhereTheServiceAsksForItsDocument(t *testing.T) {
	directory := t.TempDir()
	source := Source{Directory: directory, URL: "https://station-api.rlark.internal:18443", CAFile: filepath.Join(directory, "mounted-ca.crt")}
	// Without the CA nothing is written: the file never names a CA that is not there.
	if err := source.Store(); err == nil {
		t.Fatal("written without a CA")
	}
	if _, err := os.Stat(filepath.Join(directory, nodeapi.PointerFile)); err == nil {
		t.Fatalf("%s without its CA", nodeapi.PointerFile)
	}
	os.WriteFile(source.CAFile, []byte("the CA\n"), 0600)
	if err := source.Store(); err != nil {
		t.Fatal(err)
	}
	// Byte for byte what the installer writes (astribot/station/bootstrap).
	pointer, _ := os.ReadFile(filepath.Join(directory, nodeapi.PointerFile))
	ca, _ := os.ReadFile(filepath.Join(directory, "ca.crt"))
	if string(pointer) != `{"url":"https://station-api.rlark.internal:18443","ca":"ca.crt"}`+"\n" || string(ca) != "the CA\n" {
		t.Fatalf("wrote %q and %q", pointer, ca)
	}
	// What is there already is left as it is; what differs is replaced.
	before, _ := os.Stat(filepath.Join(directory, nodeapi.PointerFile))
	os.WriteFile(source.CAFile, []byte("another CA\n"), 0600)
	if err := source.Store(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(filepath.Join(directory, nodeapi.PointerFile))
	if ca, _ := os.ReadFile(filepath.Join(directory, "ca.crt")); !os.SameFile(before, after) || string(ca) != "another CA\n" || after.Mode().Perm() != 0644 {
		t.Fatalf("second pass: CA %q, the file written again: %v", ca, !os.SameFile(before, after))
	}
}
