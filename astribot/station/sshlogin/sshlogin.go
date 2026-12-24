// Package sshlogin is what every SSH login of RLark to a machine shares: the
// handshake over a connection that is already made, and the quoting of what
// the machine's shell is given.
package sshlogin

import (
	"context"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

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

// Quote is text as one word of the shell.
func Quote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}
