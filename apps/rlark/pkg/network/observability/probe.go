package observability

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const ProbePort = "18080"
const ProbeTimeout = 3 * time.Second

type ProbeOutcome string

const (
	ProbeSucceeded     ProbeOutcome = "success"
	ProbeTimedOut      ProbeOutcome = "timeout"
	ProbeRouteMismatch ProbeOutcome = "route_mismatch"
	ProbeBusy          ProbeOutcome = "target_busy"
	ProbeFailed        ProbeOutcome = "exchange_failed"
	ProbeDialFailed    ProbeOutcome = "dial_failed"
	ProbeDisconnected  ProbeOutcome = "disconnected"
)

type ProbeResult struct {
	Outcome ProbeOutcome
	Connect time.Duration
	RTT     time.Duration
}

const (
	ProbeReadyQuery         = "rlark-probe-ready"
	ProbeTargetReady   byte = 1
	ProbeTargetFailed  byte = 0
	ProbeTargetTimeout byte = 2
)

var (
	ErrProbeBusy         = errors.New("network probe target is busy")
	ErrInvalidProbeReply = errors.New("unexpected network probe response")
)

var probePrefix = [...]byte{'R', 'L', 'A', 'R', 'K', 1}

const probeSize = len(probePrefix) + 16

var probeBusyFrame = [probeSize]byte{'R', 'L', 'A', 'R', 'K', 0}

// ExchangeProbe confirms a response from the workload via an already selected route.
func ExchangeProbe(conn net.Conn) error {
	var sent, received [probeSize]byte
	copy(sent[:], probePrefix[:])
	if _, err := rand.Read(sent[len(probePrefix):]); err != nil {
		return err
	}
	if n, err := conn.Write(sent[:]); err != nil || n != len(sent) {
		return io.ErrShortWrite
	}
	if _, err := io.ReadFull(conn, received[:]); err != nil {
		return err
	}
	if received == probeBusyFrame {
		return ErrProbeBusy
	}
	if sent != received {
		return ErrInvalidProbeReply
	}
	return nil
}

// ServeProbeEcho runs the fixed-size diagnostic workload listener.
func ServeProbeEcho(ctx context.Context, listener net.Listener) error {
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	var workers sync.WaitGroup
	defer workers.Wait()
	active := make(chan struct{}, 16)
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case active <- struct{}{}:
		default:
			_ = conn.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
			_, _ = conn.Write(probeBusyFrame[:])
			_ = conn.Close()
			continue
		}
		workers.Go(func() {
			defer func() { <-active }()
			defer func() { _ = conn.Close() }()
			_ = conn.SetDeadline(time.Now().Add(ProbeTimeout))
			var packet [probeSize]byte
			if _, err := io.ReadFull(conn, packet[:]); err == nil && bytes.Equal(packet[:len(probePrefix)], probePrefix[:]) {
				_, _ = conn.Write(packet[:])
			}
		})
	}
}
