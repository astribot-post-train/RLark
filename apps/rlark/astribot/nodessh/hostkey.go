package nodessh

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// login is an SSH login to target, over a new connection each time it is tried.
type login struct {
	connect func() (net.Conn, *Error)
	target  string
	user    string
	auth    []ssh.AuthMethod
}

var errHostKeyChanged = errors.New("the host key changed")

// hostKeyTypes are the types of host key a machine may hold.
var hostKeyTypes = []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoRSA}

// dial logs in to the machine that holds the hostKey and shows the
// hostKeyAlgorithm that are not empty. A machine shows one of its keys, by the
// types it is asked for: a fingerprint alone does not say which to ask for, so
// a machine that shows another key is asked for its remaining types.
func (l login) dial(ctx context.Context, hostKey, hostKeyAlgorithm string) (*ssh.Client, string, *Error) {
	var asked []string // nil asks for the SSH client's own preference
	if hostKeyAlgorithm != "" {
		asked = []string{hostKeyAlgorithm}
	}
	client, shown, failure := l.handshake(ctx, hostKey, asked)
	if hostKeyAlgorithm != "" || !isAnotherKey(shown, hostKey) {
		return answer(client, shown, failure)
	}
	refused := failure
	untried := hostKeyTypes
	for range hostKeyTypes {
		last := shown.Type()
		untried = slices.DeleteFunc(slices.Clone(untried), func(keyType string) bool { return keyType == last })
		client, shown, failure = l.handshake(ctx, hostKey, untried)
		if shown == nil {
			break
		}
		if !isAnotherKey(shown, hostKey) {
			return answer(client, shown, failure)
		}
	}
	return nil, "", refused
}

func isAnotherKey(shown ssh.PublicKey, hostKey string) bool {
	return shown != nil && hostKey != "" && ssh.FingerprintSHA256(shown) != hostKey
}

func answer(client *ssh.Client, shown ssh.PublicKey, failure *Error) (*ssh.Client, string, *Error) {
	if failure != nil {
		return nil, "", failure
	}
	return client, ssh.FingerprintSHA256(shown), nil
}

// handshake logs in once. It accepts only host keys of the types asked for
// (nil for any), and answers the key shown also when the login fails.
func (l login) handshake(ctx context.Context, hostKey string, asked []string) (*ssh.Client, ssh.PublicKey, *Error) {
	conn, unconnected := l.connect()
	if unconnected != nil {
		return nil, nil, unconnected
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	setHandshakeDeadline(ctx, conn)
	var shown ssh.PublicKey
	config := &ssh.ClientConfig{
		User:              l.user,
		Auth:              l.auth,
		HostKeyAlgorithms: signatureAlgorithms(asked),
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			shown = key
			if isAnotherKey(key, hostKey) {
				return errHostKeyChanged
			}
			return nil
		},
	}
	connection, channels, requests, err := ssh.NewClientConn(conn, l.target, config)
	if err != nil {
		conn.Close()
		return nil, shown, l.failure(err, shown, hostKey, asked)
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(connection, channels, requests), shown, nil
}

// signatureAlgorithms are what SSH negotiates for the host key types: an RSA
// key signs with one of three algorithms, any other type with its own.
func signatureAlgorithms(keyTypes []string) []string {
	if i := slices.Index(keyTypes, ssh.KeyAlgoRSA); i >= 0 {
		return slices.Insert(slices.Clone(keyTypes), i, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
	}
	return keyTypes
}

// failure is why the handshake that ended with err did not log in.
func (l login) failure(err error, shown ssh.PublicKey, hostKey string, asked []string) *Error {
	var noCommon *ssh.AlgorithmNegotiationError
	switch {
	case errors.Is(err, errHostKeyChanged):
		return &Error{HostKeyChanged, fmt.Errorf("%s shows the host key %s, not %s", l.target, ssh.FingerprintSHA256(shown), hostKey)}
	case asked != nil && errors.As(err, &noCommon) && noCommon.What == "host key":
		return &Error{HostKeyChanged, fmt.Errorf("%s has no host key of the type %s", l.target, strings.Join(asked, ", "))}
	case strings.Contains(err.Error(), "unable to authenticate"):
		return &Error{LoginRejected, fmt.Errorf("%s did not accept the user %s with this password or key", l.target, l.user)}
	case isNetworkFailure(err):
		return &Error{Unreachable, fmt.Errorf("no SSH login at %s: %v", l.target, err)}
	}
	return &Error{SSHFailure, fmt.Errorf("SSH handshake with %s failed: %v", l.target, err)}
}
