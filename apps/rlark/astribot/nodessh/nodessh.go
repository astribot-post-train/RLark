// Package nodessh is how RLark logs in to a machine that is not a node yet
// with an account an administrator typed: a password login that accepts and
// answers the host key the machine shows, commands with the sudo password on
// their standard input, and the lines of a long command as they come. The
// password is the caller's: nothing here keeps it.
package nodessh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"golang.org/x/crypto/ssh"
)

// The reasons a login or sudo is refused, each one an administrator acts on differently.
const (
	Unreachable          = "Unreachable"
	HostKeyChanged       = "HostKeyChanged"
	LoginRejected        = "LoginRejected"
	NoSudo               = "NoSudo"
	SudoPasswordRejected = "SudoPasswordRejected"
	RelayRejected        = "RelayRejected"
	SSHFailure           = "SSHFailure"
)

// Error is a refusal with its reason.
type Error struct {
	Reason string
	Err    error
}

func (e *Error) Error() string { return e.Err.Error() }

// Host is a machine and the account logged in to. With HostKey (a SHA256
// fingerprint) empty the machine is not known before and its key is accepted;
// with it, a machine without that key is refused before anything is sent to
// authenticate. A non-empty HostKeyAlgorithm is the type of key it must show.
type Host struct {
	Address                   string
	Port                      int
	User                      string
	HostKey, HostKeyAlgorithm string
}

func (h Host) target() string { return net.JoinHostPort(h.Address, strconv.Itoa(h.Port)) }

// DialPinned logs in with the password (also as the answer to every
// keyboard-interactive question) and answers the SHA256 fingerprint of the
// host key the machine showed.
func DialPinned(ctx context.Context, host Host, password []byte) (*ssh.Client, string, *Error) {
	return login{host, directly(ctx, host.target()), passwordAuth(password)}.dial(ctx)
}

// DialKey logs in with the key.
func DialKey(ctx context.Context, host Host, key ssh.Signer) (*ssh.Client, string, *Error) {
	return login{host, directly(ctx, host.target()), []ssh.AuthMethod{ssh.PublicKeys(key)}}.dial(ctx)
}

var dialer = net.Dialer{Timeout: 10 * time.Second}

// handshakeTimeout bounds a site relay's answer, and the SSH handshake.
const handshakeTimeout = 20 * time.Second

// directly connects to target itself.
func directly(ctx context.Context, target string) func() (net.Conn, *Error) {
	return func() (net.Conn, *Error) {
		conn, err := dialer.DialContext(ctx, "tcp", target)
		if err != nil {
			return nil, &Error{Unreachable, fmt.Errorf("cannot reach %s: %v", target, err)}
		}
		return conn, nil
	}
}

// passwordAuth answers the password, also to every keyboard-interactive question.
func passwordAuth(password []byte) []ssh.AuthMethod {
	return []ssh.AuthMethod{
		ssh.Password(string(password)),
		ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = string(password)
			}
			return answers, nil
		}),
	}
}

func isNetworkFailure(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var networkError net.Error
	return errors.As(err, &networkError)
}
