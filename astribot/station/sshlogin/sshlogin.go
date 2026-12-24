// Package sshlogin is what RLark's two ways of logging in to a machine share:
// the Gateway's, to one an administrator typed an account for, and
// station-controller's, with the accounts of a NodeClass. How the connection
// is made, and what a failure is called, is each one's own.
package sshlogin

import (
	"context"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// HostKeyMismatchError is a host that showed another key than the one it is known by. Nothing was sent to it.
type HostKeyMismatchError struct{ Received string }

func (e *HostKeyMismatchError) Error() string {
	return "SSH host key fingerprint mismatch: received " + e.Received
}

// HostKeyPin holds a host to the SHA256 fingerprint it is known by; without one any key is accepted. Shown is the
// key the host showed, empty when it came to none.
type HostKeyPin struct{ Known, Shown string }

// Check is an ssh.HostKeyCallback, which runs before anything is sent to authenticate.
func (p *HostKeyPin) Check(_ string, _ net.Addr, key ssh.PublicKey) error {
	p.Shown = ssh.FingerprintSHA256(key)
	if p.Known != "" && p.Shown != p.Known {
		return &HostKeyMismatchError{Received: p.Shown}
	}
	return nil
}

// Handshake logs in over conn, which is closed when that fails or ctx ends first. A deadline the caller set on conn
// for the handshake is taken off again.
func Handshake(ctx context.Context, conn net.Conn, address string, config *ssh.ClientConfig) (*ssh.Client, error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	transport, channels, requests, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		stop()
		_ = conn.Close()
		return nil, err
	}
	if !stop() {
		_ = transport.Close()
		return nil, ctx.Err()
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(transport, channels, requests), nil
}

// Rejected says whether a handshake failed because the host refused the account; the library has no error of its own for it.
func Rejected(err error) bool { return strings.Contains(err.Error(), "unable to authenticate") }

// Quote is text as one word of the shell.
func Quote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}
