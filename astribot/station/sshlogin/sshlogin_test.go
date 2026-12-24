package sshlogin

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// tunnelled is a connection like one through a jump host, which takes no deadline.
type tunnelled struct{ net.Conn }

func (tunnelled) SetDeadline(time.Time) error { return errors.New("deadline not supported") }

func TestHandshakeEndsWithoutAnAnswer(t *testing.T) {
	config := &ssh.ClientConfig{User: "operator", HostKeyCallback: ssh.InsecureIgnoreHostKey()}
	cancelled, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	for name, attempt := range map[string]struct {
		ctx     context.Context
		timeout time.Duration
	}{
		"timeout":   {t.Context(), 50 * time.Millisecond},
		"cancelled": {cancelled, time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			near, far := net.Pipe()
			defer far.Close()
			ended := make(chan error, 1)
			go func() {
				_, err := Handshake(attempt.ctx, tunnelled{near}, "192.0.2.8:22", attempt.timeout, config)
				ended <- err
			}()
			select {
			case err := <-ended:
				if err == nil {
					t.Fatal("a silent machine was logged in to")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the handshake did not end")
			}
		})
	}
}
