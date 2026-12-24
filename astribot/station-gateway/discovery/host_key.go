package discovery

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// errKeyRead ends an SSH handshake as soon as the host has shown its key:
// before the client would name an account or send anything to prove one.
var errKeyRead = errors.New("the host key is read")

type sshObservation struct {
	Banner      string
	Algorithm   string
	Fingerprint string
}

// replayedConn is a connection whose first bytes were read already and are read again from reader.
type replayedConn struct {
	net.Conn
	reader io.Reader
}

func (c replayedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// readBanner reads the line an SSH server begins with, and returns with it the
// connection as it was before; "" when the host does not speak SSH.
func readBanner(conn net.Conn) (string, net.Conn) {
	reader := bufio.NewReaderSize(conn, 512)
	read, err := reader.ReadSlice('\n')
	line := string(read)
	if err != nil || len(line) > 255 || !strings.HasPrefix(line, "SSH-") {
		return "", nil
	}
	banner := strings.TrimSpace(line)
	return banner[:min(len(banner), 200)], replayedConn{conn, io.MultiReader(strings.NewReader(line), reader)}
}

// hostKey returns the banner and host key the host at the address shows,
// empty if none answers there in time. The host is not asked to authenticate
// anybody.
func hostKey(ctx context.Context, address string, algorithms []string) sshObservation {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return sshObservation{}
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	banner, replayed := readBanner(conn)
	if banner == "" {
		return sshObservation{}
	}
	observed := sshObservation{Banner: banner}
	config := &ssh.ClientConfig{HostKeyAlgorithms: algorithms,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			observed.Algorithm = key.Type()
			observed.Fingerprint = ssh.FingerprintSHA256(key)
			return errKeyRead
		}}
	_, _, _, _ = ssh.NewClientConn(replayed, address, config)
	return observed
}

// hostKeyAlgorithms are the kinds of host key a scanned host may show.
var hostKeyAlgorithms = []string{
	ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
	ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
}
