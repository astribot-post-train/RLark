package nodessh

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

// machineHolding serves password logins on a machine with the host keys, and counts the passwords it was sent.
func machineHolding(t *testing.T, keys ...any) (host string, port int, fingerprints []string, tried *atomic.Int32) {
	t.Helper()
	tried = &atomic.Int32{}
	config := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
		tried.Add(1)
		return nil, nil
	}}
	for _, key := range keys {
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		config.AddHostKey(signer)
		fingerprints = append(fingerprints, ssh.FingerprintSHA256(signer.PublicKey()))
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				if _, channels, requests, err := ssh.NewServerConn(conn, config); err == nil {
					go ssh.DiscardRequests(requests)
					for range channels {
					}
				}
			}()
		}
	}()
	address := listener.Addr().(*net.TCPAddr)
	return address.IP.String(), address.Port, fingerprints, tried
}

// A machine that shows another key than the one expected is refused before
// the password is sent; with no key expected, the key shown is answered.
func TestDialRefusesAChangedHostKeyBeforeThePassword(t *testing.T) {
	_, private, _ := ed25519.GenerateKey(rand.Reader)
	host, number, fingerprints, tried := machineHolding(t, private)
	shown := fingerprints[0]

	_, _, failure := DialPinned(context.Background(), Host{Address: host, Port: number, User: "ops", HostKey: "SHA256:" + strings.Repeat("A", 43)}, []byte("pw"))
	if failure == nil || failure.Reason != HostKeyChanged || tried.Load() != 0 {
		t.Fatalf("a changed key: %v, password tried %d times", failure, tried.Load())
	}
	client, key, failure := DialPinned(context.Background(), Host{Address: host, Port: number, User: "ops"}, []byte("pw"))
	if failure != nil || key != shown {
		t.Fatalf("first login: %q %v", key, failure)
	}
	client.Close()
	client, _, failure = DialPinned(context.Background(), Host{Address: host, Port: number, User: "ops", HostKey: shown}, []byte("pw"))
	if failure != nil {
		t.Fatal(failure)
	}
	client.Close()
	if tried.Load() != 2 {
		t.Fatalf("password tried %d times", tried.Load())
	}
}

// A machine with several host keys shows the pinned one, though it is not the
// type the SSH client asks for first; a key it does not hold is still refused
// before the password is sent.
func TestDialFindsThePinnedKeyAmongTheMachinesKeys(t *testing.T) {
	ecdsaKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	_, ed25519Key, _ := ed25519.GenerateKey(rand.Reader)
	host, port, fingerprints, tried := machineHolding(t, ecdsaKey, rsaKey, ed25519Key)
	absent := "SHA256:" + strings.Repeat("A", 43)
	for name, pin := range map[string]struct{ hostKey, algorithm, shown string }{
		"ed25519 fingerprint":           {fingerprints[2], "", fingerprints[2]},
		"ed25519 fingerprint and type":  {fingerprints[2], ssh.KeyAlgoED25519, fingerprints[2]},
		"ed25519 type":                  {"", ssh.KeyAlgoED25519, fingerprints[2]},
		"rsa fingerprint":               {fingerprints[1], "", fingerprints[1]},
		"rsa type":                      {"", ssh.KeyAlgoRSA, fingerprints[1]},
		"absent fingerprint":            {absent, "", ""},
		"absent fingerprint, held type": {absent, ssh.KeyAlgoED25519, ""},
		"absent type":                   {"", ssh.KeyAlgoECDSA521, ""},
		"fingerprint of another type":   {fingerprints[0], ssh.KeyAlgoED25519, ""},
	} {
		t.Run(name, func(t *testing.T) {
			tried.Store(0)
			client, shown, failure := DialPinned(context.Background(), Host{host, port, "ops", pin.hostKey, pin.algorithm}, []byte("pw"))
			if pin.shown == "" {
				if failure == nil || failure.Reason != HostKeyChanged || tried.Load() != 0 {
					t.Fatalf("logged in or not refused for its key: %v, password tried %d times", failure, tried.Load())
				}
				return
			}
			if failure != nil || shown != pin.shown || tried.Load() != 1 {
				t.Fatalf("login: %q %v, password tried %d times", shown, failure, tried.Load())
			}
			client.Close()
		})
	}
}
