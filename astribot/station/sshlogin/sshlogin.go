// Package sshlogin is what every SSH login of RLark to a machine shares: the
// handshake over a connection that is already made, the host key the machine
// is held to, and the quoting of what the machine's shell is given.
package sshlogin

import (
	"context"
	"net"
	"slices"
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
// key the host showed, nil when it came to none.
type HostKeyPin struct {
	Known string
	Shown ssh.PublicKey
}

// Check is an ssh.HostKeyCallback, which runs before anything is sent to authenticate.
func (p *HostKeyPin) Check(_ string, _ net.Addr, key ssh.PublicKey) error {
	p.Shown = key
	if shown := ssh.FingerprintSHA256(key); p.Known != "" && shown != p.Known {
		return &HostKeyMismatchError{Received: shown}
	}
	return nil
}

// Handshake logs in over conn within timeout, or until ctx ends. It closes
// conn unless it answers a client.
func Handshake(ctx context.Context, conn net.Conn, address string, timeout time.Duration, config *ssh.ClientConfig) (*ssh.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// A connection through a jump host takes no deadline: closing it is what ends its handshake.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(timeout))
	transport, channels, requests, err := ssh.NewClientConn(conn, address, config)
	// The connection is closed, or about to be, when ctx ended first.
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(transport, channels, requests), nil
}

// Rejected says whether a handshake failed because the host refused the account; the library has no error of its own for it.
func Rejected(err error) bool { return strings.Contains(err.Error(), "unable to authenticate") }

// Assign sets shell variables, on one line, for a script that follows: names and values in turn.
func Assign(namesAndValues ...string) string {
	var out []string
	for pair := range slices.Chunk(namesAndValues, 2) {
		out = append(out, pair[0]+"="+Quote(pair[1]))
	}
	return strings.Join(out, " ") + "\n"
}

// Quote is text as one word of the shell.
func Quote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}
