package observability

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProbeEchoAndCancellation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeProbeEcho(ctx, listener) }()

	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	require.NoError(t, err)
	require.NoError(t, ExchangeProbe(conn))
	require.NoError(t, conn.Close())

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("probe listener did not stop after cancellation")
	}
}

func TestProbeEchoClosesIncompleteRequestAfterDeadline(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeProbeEcho(ctx, listener) }()
	defer func() {
		cancel()
		<-done
	}()

	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.Write(probePrefix[:])
	require.NoError(t, err)
	_ = conn.SetReadDeadline(time.Now().Add(ProbeTimeout + time.Second))
	buffer := make([]byte, 1)
	_, err = conn.Read(buffer)
	require.Error(t, err, "incomplete probe payload must not be echoed")
}
