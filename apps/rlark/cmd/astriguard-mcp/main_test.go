package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveGatewayCredentialsFromRLarkctlConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"url":"https://gw.example.com/","token":"tok-123"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RLARKCTL_CONFIG", cfgPath)
	t.Setenv("RLARK_TOKEN", "")
	t.Setenv("RLARKCTL_TOKEN", "")

	url, tok, err := resolveGatewayCredentials("", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if url != "https://gw.example.com" || tok != "tok-123" {
		t.Fatalf("got (%q, %q), want (https://gw.example.com, tok-123)", url, tok)
	}

	// Do not leak saved login token to a different Gateway URL.
	url, tok, err = resolveGatewayCredentials("https://other.example.com", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if url != "https://other.example.com" || tok != "" {
		t.Fatalf("got (%q, %q), want token cleared for different URL", url, tok)
	}

	// Refuse world/group-readable config files holding a token.
	if err := os.Chmod(cfgPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := resolveGatewayCredentials("", ""); err == nil {
		t.Fatal("expected error for insecure 0644 config file")
	}
}
