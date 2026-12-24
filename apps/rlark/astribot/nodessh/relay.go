package nodessh

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// bufferedConn preserves bytes a relay target may send immediately after its
// acknowledgement while the bounded line reader is still active.
type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(buffer []byte) (int, error) { return c.reader.Read(buffer) }

// DialRelay asks an authenticated Station Hub relay to connect to target, then
// performs the ordinary pinned SSH/password handshake over the returned byte
// stream. Only the relay token and target address are sent to the Hub.
func DialRelay(ctx context.Context, relayEndpoint, token string, target Target, password []byte) (*ssh.Client, string, *Error) {
	if strings.TrimSpace(token) == "" || strings.ContainsAny(token, "\r\n \t") {
		return nil, "", &Error{RelayRejected, errors.New("relay token is missing or malformed")}
	}
	conn, err := dialer.DialContext(ctx, "tcp", relayEndpoint)
	if err != nil {
		return nil, "", &Error{Unreachable, fmt.Errorf("cannot reach site relay %s: %v", relayEndpoint, err)}
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
	reader := bufio.NewReaderSize(conn, 1)
	if failure := requestRelay(conn, reader, token, target); failure != nil {
		_ = conn.Close()
		return nil, "", failure
	}
	return login(ctx, &bufferedConn{Conn: conn, reader: reader}, target, passwordAuth(password))
}

// requestRelay has the relay connect to the target and reads its acknowledgement.
func requestRelay(conn net.Conn, reader *bufio.Reader, token string, target Target) *Error {
	if _, err := fmt.Fprintf(conn, "gateway %s %s\n", token, target.endpoint()); err != nil {
		return &Error{Unreachable, fmt.Errorf("write site relay request: %v", err)}
	}
	// The connection's deadline bounds the read; the length only rejects garbage.
	line, err := reader.ReadString('\n')
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return &Error{RelayRejected, errors.New("site relay closed without confirming the target connection")}
	case err != nil && isNetworkFailure(err):
		return &Error{Unreachable, fmt.Errorf("read site relay response: %v", err)}
	case err != nil || len(line) > 256:
		return &Error{RelayRejected, errors.New("site relay did not confirm the target connection")}
	case line != "ok\n":
		return &Error{RelayRejected, errors.New("site relay refused the target connection")}
	}
	return nil
}
