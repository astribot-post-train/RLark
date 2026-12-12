package utils

import (
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xtaci/smux"
)

type unsupportedDeadlineConn struct {
	net.Conn
	closes atomic.Int64
}

func (*unsupportedDeadlineConn) SetDeadline(time.Time) error {
	return errors.New("deadline unsupported")
}

func (c *unsupportedDeadlineConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}

func TestRelayUnsupportedDeadlineDrains(t *testing.T) {
	for _, bothUnsupported := range []bool{false, true} {
		t.Run(map[bool]string{false: "one", true: "both"}[bothUnsupported], func(t *testing.T) {
			origin, originPeer := net.Pipe()
			remote, remotePeer := net.Pipe()
			defer func() { _ = origin.Close(); _ = remote.Close(); _ = originPeer.Close(); _ = remotePeer.Close() }()
			one := &unsupportedDeadlineConn{Conn: origin}
			two := remote
			if bothUnsupported {
				two = &unsupportedDeadlineConn{Conn: remote}
			}
			done := make(chan struct{})
			go func() { _, _ = relayConnectionsWithDrainTimeout(one, two, 50*time.Millisecond); close(done) }()
			_ = originPeer.Close()
			select {
			case <-done:
				t.Fatal("relay skipped the opposite-direction drain budget")
			case <-time.After(10 * time.Millisecond):
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("unsupported deadline retained an ended stream")
			}
			if bothUnsupported {
				require.Equal(t, int64(1), one.closes.Load())
				require.Equal(t, int64(1), two.(*unsupportedDeadlineConn).closes.Load())
			}
		})
	}
}

func TestRelayCompletedDrainCancelsFallback(t *testing.T) {
	origin, originPeer := net.Pipe()
	remote, remotePeer := net.Pipe()
	defer func() { _ = origin.Close(); _ = remote.Close() }()
	one := &unsupportedDeadlineConn{Conn: origin}
	two := &unsupportedDeadlineConn{Conn: remote}
	done := make(chan struct{})
	go func() { _, _ = relayConnectionsWithDrainTimeout(one, two, 50*time.Millisecond); close(done) }()
	_ = originPeer.Close()
	_ = remotePeer.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("completed drain did not return")
	}
	time.Sleep(75 * time.Millisecond)
	require.Zero(t, one.closes.Load(), "canceled fallback must not close returned connections later")
	require.Zero(t, two.closes.Load())
}

func TestRelayActiveStreamsHaveNoDrainTimer(t *testing.T) {
	origin, originPeer := net.Pipe()
	remote, remotePeer := net.Pipe()
	defer func() { _ = origin.Close(); _ = remote.Close(); _ = originPeer.Close(); _ = remotePeer.Close() }()
	one := &unsupportedDeadlineConn{Conn: origin}
	two := &unsupportedDeadlineConn{Conn: remote}
	done := make(chan struct{})
	go func() { _, _ = relayConnectionsWithDrainTimeout(one, two, 20*time.Millisecond); close(done) }()
	time.Sleep(50 * time.Millisecond)
	require.Zero(t, one.closes.Load())
	require.Zero(t, two.closes.Load())
	_ = originPeer.SetDeadline(time.Now().Add(time.Second))
	_ = remotePeer.SetDeadline(time.Now().Add(time.Second))
	for _, pair := range [][2]net.Conn{{originPeer, remotePeer}, {remotePeer, originPeer}} {
		written := make(chan error, 1)
		go func() { _, err := pair[0].Write([]byte("active")); written <- err }()
		data := make([]byte, 6)
		_, err := io.ReadFull(pair[1], data)
		require.NoError(t, err)
		require.Equal(t, "active", string(data))
		require.NoError(t, <-written)
	}
	_ = originPeer.Close()
	_ = remotePeer.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("active stream did not drain after peers exited")
	}
}

// A peer that half-closes its multiplexed stream and stops reading leaves the opposite copy blocked in Write,
// waiting for a window update that never comes; the drain deadline must end that Write too.
func TestRelayDrainEndsWriteToClosedStream(t *testing.T) {
	config := smux.DefaultConfig()
	config.Version = 2 // per-stream windows, as the agent's tunnel has
	clientConn, serverConn := net.Pipe()
	client, err := smux.Client(clientConn, config)
	require.NoError(t, err)
	server, err := smux.Server(serverConn, config)
	require.NoError(t, err)
	defer func() { _ = client.Close(); _ = server.Close() }()
	opened, err := client.OpenStream()
	require.NoError(t, err)
	_, err = opened.Write([]byte("GET"))
	require.NoError(t, err)
	stream, err := server.AcceptStream()
	require.NoError(t, err)

	target, targetPeer := net.Pipe()
	defer func() { _ = targetPeer.Close() }()
	go func() { _, _ = io.Copy(io.Discard, targetPeer) }()
	go func() { // the target answers without end, as a camera stream does
		chunk := make([]byte, 32<<10)
		for {
			if _, err := targetPeer.Write(chunk); err != nil {
				return
			}
		}
	}()
	done := make(chan struct{})
	go func() { _, _ = relayConnectionsWithDrainTimeout(stream, target, 50*time.Millisecond); close(done) }()
	time.Sleep(50 * time.Millisecond) // the stream's window fills
	require.NoError(t, opened.CloseWrite())
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a copy blocked writing to a half-closed stream outlived the drain")
	}
}

// The server's SSH relay: the agent ends its side of the tunnel stream (smux's FIN is the same for Close and
// CloseWrite) and reads no more, while the SSH client keeps sending. The channel has no deadlines, so the copy
// blocked writing to the stream must be ended by closing both once the drain is over.
func TestRelayStreamsDrainEndsWriteToClosedStream(t *testing.T) {
	config := smux.DefaultConfig()
	config.Version = 2
	clientConn, serverConn := net.Pipe()
	client, err := smux.Client(clientConn, config)
	require.NoError(t, err)
	server, err := smux.Server(serverConn, config)
	require.NoError(t, err)
	defer func() { _ = client.Close(); _ = server.Close() }()
	stream, err := server.OpenStream()
	require.NoError(t, err)
	_, err = stream.Write([]byte("tcp/target\n"))
	require.NoError(t, err)
	agent, err := client.AcceptStream()
	require.NoError(t, err)
	require.NoError(t, agent.Close())

	channel, channelPeer := io.Pipe()
	sshChannel := struct {
		io.Reader
		io.Writer
		io.Closer
	}{channel, io.Discard, channel}
	go func() { // the SSH client sends without end
		chunk := make([]byte, 32<<10)
		for {
			if _, err := channelPeer.Write(chunk); err != nil {
				return
			}
		}
	}()
	done := make(chan struct{})
	go func() { relayStreamsWithDrainTimeout(sshChannel, stream, 50*time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a copy blocked writing to a closed tunnel stream outlived the drain")
	}
}
