package containernode

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImageUserByNameOrNumber(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc/passwd"), []byte("root:x:0:0::/root:/bin/sh\nmodel:x:1000:1001::/home/model:/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc/group"), []byte("root:x:0:\nvideo:x:44:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for spec, want := range map[string][2]int64{"": {0, 0}, "65532": {65532, 0}, "65532:65532": {65532, 65532},
		"model": {1000, 1001}, "model:video": {1000, 44}, "12:video": {12, 44}} {
		uid, gid, err := imageUser(root, spec)
		if err != nil || [2]int64{uid, gid} != want {
			t.Errorf("imageUser(%q) = %d, %d, %v; want %v", spec, uid, gid, err, want)
		}
	}
	if _, _, err := imageUser(root, "nobody"); err == nil {
		t.Error("a user the image does not have was accepted")
	}
}
