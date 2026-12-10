package tun

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
	"github.com/stretchr/testify/require"
)

func TestLegacyTCPProxyDoesNotInjectReadinessByte(t *testing.T) {
	backend, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = backend.Close() }()
	go func() {
		conn, err := backend.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.Copy(conn, conn)
	}()

	proxySide, clientSide := net.Pipe()
	go NewProxy().handleConnection(utils.NewWrapConn(proxySide))
	payload := []byte{1, 'l', 'e', 'g', 'a', 'c', 'y'}
	_, err = clientSide.Write([]byte("tcp://" + backend.Addr().String() + "\n"))
	require.NoError(t, err)
	_, err = clientSide.Write(payload)
	require.NoError(t, err)
	require.NoError(t, clientSide.SetReadDeadline(time.Now().Add(time.Second)))
	response := make([]byte, len(payload))
	_, err = io.ReadFull(clientSide, response)
	require.NoError(t, err)
	require.Equal(t, payload, response, "ordinary proxy traffic must not receive a probe readiness prefix")
	_ = clientSide.Close()
}

func TestOrdinaryProxyDoesNotSendReadinessOnDialFailure(t *testing.T) {
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := reservation.Addr().String()
	require.NoError(t, reservation.Close())
	proxySide, clientSide := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); NewProxy().handleConnection(utils.NewWrapConn(proxySide)) }()
	_, err = clientSide.Write([]byte("tcp://" + address + "\n"))
	require.NoError(t, err)
	require.NoError(t, clientSide.SetReadDeadline(time.Now().Add(time.Second)))
	_, err = clientSide.Read(make([]byte, 1))
	require.Error(t, err)
	_ = clientSide.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("proxy connection did not close")
	}
}
