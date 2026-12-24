package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func TestPublishIdentityHoldsOnlyThePublicKey(t *testing.T) {
	key, _ := wgtypes.GeneratePrivateKey()
	path := filepath.Join(t.TempDir(), "identity.json")
	if err := publishIdentity(path, key); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != `{"publicKey":"`+key.PublicKey().String()+`"}` {
		t.Fatalf("identity file %s", data)
	}
}

func TestKeyPersists(t *testing.T) {
	p := filepath.Join(t.TempDir(), "identity", "private.key")
	a, err := keyFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := keyFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatal("identity changed on restart")
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Fatalf("unexpected key mode %s", fi.Mode())
	}
}

func TestInvalidKeyIsNotReplaced(t *testing.T) {
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte("corrupt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := keyFile(p); err == nil {
		t.Fatal("accepted corrupt identity")
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "corrupt\n" {
		t.Fatal("replaced existing identity")
	}
}
