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
	"strings"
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

// Target is the login of one machine.
type Target struct {
	Address string
	Port    int
	User    string
	// HostKey is the SHA256 fingerprint the machine must show. Empty means it is not known before, and the key
	// it shows is accepted.
	HostKey string
	// HostKeyAlgorithm, recorded during discovery, must match the negotiated one unless it is empty.
	HostKeyAlgorithm string
}

func (t Target) endpoint() string { return net.JoinHostPort(t.Address, strconv.Itoa(t.Port)) }

// DialPinned logs in with the password (also as the answer to every
// keyboard-interactive question) and answers the SHA256 fingerprint of the
// host key the machine showed. A machine that shows another key than
// target.HostKey is refused before anything is sent to authenticate.
func DialPinned(ctx context.Context, target Target, password []byte) (*ssh.Client, string, *Error) {
	return dialMachine(ctx, target, passwordAuth(password))
}

// DialKey logs in with the key, to a machine that must show the pinned host key.
func DialKey(ctx context.Context, target Target, key ssh.Signer) (*ssh.Client, string, *Error) {
	return dialMachine(ctx, target, []ssh.AuthMethod{ssh.PublicKeys(key)})
}

func dialMachine(ctx context.Context, target Target, auth []ssh.AuthMethod) (*ssh.Client, string, *Error) {
	conn, err := dialer.DialContext(ctx, "tcp", target.endpoint())
	if err != nil {
		return nil, "", &Error{Unreachable, fmt.Errorf("cannot reach %s: %v", target.endpoint(), err)}
	}
	return login(ctx, conn, target, auth)
}

var dialer = net.Dialer{Timeout: 10 * time.Second}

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

// login performs the SSH handshake over a connection that reaches the target.
func login(ctx context.Context, conn net.Conn, target Target, auth []ssh.AuthMethod) (*ssh.Client, string, *Error) {
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	setHandshakeDeadline(ctx, conn)
	shown := ""
	config := &ssh.ClientConfig{
		User: target.User,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			shown = ssh.FingerprintSHA256(key)
			if target.HostKey != "" && shown != target.HostKey {
				return errHostKeyChanged
			}
			if target.HostKeyAlgorithm != "" && key.Type() != target.HostKeyAlgorithm {
				return errHostKeyAlgorithmChanged
			}
			return nil
		},
	}
	connection, channels, requests, err := ssh.NewClientConn(conn, target.endpoint(), config)
	if err != nil {
		conn.Close()
		return nil, "", loginFailure(err, target, shown)
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(connection, channels, requests), shown, nil
}

var errHostKeyChanged = errors.New("the host key changed")
var errHostKeyAlgorithmChanged = errors.New("the host key algorithm changed")

// loginFailure gives a failed handshake the reason an administrator acts on.
func loginFailure(err error, target Target, shown string) *Error {
	endpoint := target.endpoint()
	switch {
	case errors.Is(err, errHostKeyChanged):
		return &Error{HostKeyChanged, fmt.Errorf("%s shows the host key %s, not %s", endpoint, shown, target.HostKey)}
	case errors.Is(err, errHostKeyAlgorithmChanged):
		return &Error{HostKeyChanged, fmt.Errorf("%s shows a different host key algorithm than the scanned candidate", endpoint)}
	case strings.Contains(err.Error(), "unable to authenticate"):
		return &Error{LoginRejected, fmt.Errorf("%s did not accept the user %s with this password or key", endpoint, target.User)}
	case isNetworkFailure(err):
		return &Error{Unreachable, fmt.Errorf("no SSH login at %s: %v", endpoint, err)}
	}
	return &Error{SSHFailure, fmt.Errorf("SSH handshake with %s failed: %v", endpoint, err)}
}

func setHandshakeDeadline(ctx context.Context, conn net.Conn) {
	deadline := time.Now().Add(20 * time.Second)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	_ = conn.SetDeadline(deadline)
}

func isNetworkFailure(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var networkError net.Error
	return errors.As(err, &networkError)
}
