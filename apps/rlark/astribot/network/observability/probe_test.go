package observability

import (
	"bytes"
	"context"
	"io"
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
		require.NoError(t, <-done)
	}()

	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, err = conn.Write(probePrefix[:])
	require.NoError(t, err)
	_ = conn.SetReadDeadline(time.Now().Add(ProbeTimeout + time.Second))
	buffer := make([]byte, 1)
	_, err = conn.Read(buffer)
	require.Error(t, err, "incomplete probe payload must not be echoed")
}

func TestExchangeProbeClassifiesBusyAndRejectsInvalidEcho(t *testing.T) {
	t.Run("busy", func(t *testing.T) {
		client, server := net.Pipe()
		defer func() { _ = client.Close() }()
		defer func() { _ = server.Close() }()
		go func() {
			var request [probeSize]byte
			if _, err := io.ReadFull(server, request[:]); err == nil {
				_, _ = server.Write(probeBusyFrame[:])
			}
		}()
		require.ErrorIs(t, ExchangeProbe(client), ErrProbeBusy)
	})

	t.Run("invalid echo", func(t *testing.T) {
		client, server := net.Pipe()
		defer func() { _ = client.Close() }()
		defer func() { _ = server.Close() }()
		go func() {
			var response [probeSize]byte
			if _, err := io.ReadFull(server, response[:]); err == nil {
				response[len(response)-1] ^= 0xff
				_, _ = server.Write(response[:])
			}
		}()
		require.ErrorContains(t, ExchangeProbe(client), "unexpected network probe response")
	})
}

func TestProbeReadyUsesVersionedMagicFrame(t *testing.T) {
	for _, connected := range []bool{true, false} {
		var frame bytes.Buffer
		require.NoError(t, WriteProbeReady(&frame, connected))
		ready, err := ReadProbeReady(&frame)
		require.NoError(t, err)
		require.Equal(t, connected, ready)
	}
	_, err := ReadProbeReady(bytes.NewBufferString("OLDMAGIC"))
	require.ErrorIs(t, err, ErrInvalidProbeReply)
}
