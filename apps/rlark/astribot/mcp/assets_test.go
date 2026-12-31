package mcp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFSAssetIndexScanAndMissingRoot(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	idx := NewFSAssetIndex(missing)
	entries, err := idx.ListAssets(t.Context(), "", "")
	if err != nil {
		t.Fatalf("missing root should not error: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries for missing root, got %d", len(entries))
	}

	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "s1u", "v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "s1u", "v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "g1", "v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(outside, "escape-sdk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "s1u", "v1", "default_spec.json"), []byte(`{"arms":2,"hz":50}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "s1u", "v2", "default_spec.yaml"), []byte("arms: 2\nhz: 100\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.json"), []byte(`{"secret":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlink escaping outside root must be ignored.
	if err := os.Symlink(filepath.Join(outside, "escape-sdk"), filepath.Join(root, "s1u", "escape")); err != nil {
		t.Fatal(err)
	}
	// Symlinked default_spec pointing outside root must be ignored.
	if err := os.Symlink(filepath.Join(outside, "secret.json"), filepath.Join(root, "g1", "v1", "default_spec.json")); err != nil {
		t.Fatal(err)
	}

	idx = NewFSAssetIndex(root)
	all, err := idx.ListAssets(t.Context(), "", "")
	if err != nil {
		t.Fatalf("ListAssets: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected 3 entries (symlink skipped), got %d: %+v", len(all), all)
	}
	if all[0].RobotType != "g1" || all[0].DefaultSpec != nil {
		t.Errorf("expected g1/v1 with nil spec (external symlink ignored), got %+v", all[0])
	}
	if all[1].RobotType != "s1u" || all[1].SDKVersion != "v1" || all[1].DefaultSpec["hz"] != float64(50) {
		t.Errorf("unexpected s1u/v1 entry: %+v", all[1])
	}
	if all[2].RobotType != "s1u" || all[2].SDKVersion != "v2" || all[2].DefaultSpec["hz"] != float64(100) {
		t.Errorf("unexpected s1u/v2 entry: %+v", all[2])
	}

	filtered, err := idx.ListAssets(t.Context(), "s1u", "v1")
	if err != nil || len(filtered) != 1 || filtered[0].SDKVersion != "v1" {
		t.Fatalf("filtered ListAssets mismatch: entries=%+v err=%v", filtered, err)
	}
}

func TestFSAssetIndexRejectsTraversal(t *testing.T) {
	idx := NewFSAssetIndex(t.TempDir())
	for _, tc := range []struct{ robot, sdk string }{
		{"../etc", ""},
		{"", "../passwd"},
		{"s1u/../../etc", ""},
		{"/etc", ""},
		{"s1u..evil", ""},
	} {
		if _, err := idx.ListAssets(t.Context(), tc.robot, tc.sdk); err == nil {
			t.Errorf("expected traversal rejection for robot=%q sdk=%q", tc.robot, tc.sdk)
		}
	}
}
