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

const (
	ProbePort          = "18080"
	ProbeSetupTimeout  = 3 * time.Second
	ProbeTargetTimeout = 2 * time.Second
	ProbeTimeout       = 3 * time.Second
)

type ProbeOutcome string

const (
	ProbeSucceeded         ProbeOutcome = "success"
	ProbeTimedOut          ProbeOutcome = "timeout"
	ProbeRouteMismatch     ProbeOutcome = "route_mismatch"
	ProbeBusy              ProbeOutcome = "target_busy"
	ProbeFailed            ProbeOutcome = "exchange_failed"
	ProbeDialFailed        ProbeOutcome = "dial_failed"
	ProbeDisconnected      ProbeOutcome = "disconnected"
	ProbeUnconfirmed       ProbeOutcome = "sidecar_unconfirmed"
	ProbeTargetUnavailable ProbeOutcome = "target_unavailable"
)

type ProbeResult struct {
	Outcome ProbeOutcome
	Connect time.Duration
	RTT     time.Duration
}

const ProbeReadyQuery = "rlark-probe-ready"

const (
	probeTargetFailed byte = 0
	probeTargetReady  byte = 1
)

var (
	ErrProbeBusy         = errors.New("network probe target is busy")
	ErrInvalidProbeReply = errors.New("unexpected network probe response")
)

var probePrefix = [...]byte{'R', 'L', 'A', 'R', 'K', 1}
var probeReadyPrefix = [...]byte{'R', 'L', 'A', 'R', 'K', 'R', 1}

const probeSize = len(probePrefix) + 16

var probeBusyFrame = [probeSize]byte{'R', 'L', 'A', 'R', 'K', 0}

func WriteProbeReady(w io.Writer, connected bool) error {
	frame := [len(probeReadyPrefix) + 1]byte{}
	copy(frame[:], probeReadyPrefix[:])
	if connected {
		frame[len(probeReadyPrefix)] = probeTargetReady
	}
	n, err := w.Write(frame[:])
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	return err
}

func ReadProbeReady(r io.Reader) (bool, error) {
	var frame [len(probeReadyPrefix) + 1]byte
	if _, err := io.ReadFull(r, frame[:]); err != nil {
		return false, err
	}
	if !bytes.Equal(frame[:len(probeReadyPrefix)], probeReadyPrefix[:]) {
		return false, ErrInvalidProbeReply
	}
	switch frame[len(probeReadyPrefix)] {
	case probeTargetReady:
		return true, nil
	case probeTargetFailed:
		return false, nil
	default:
		return false, ErrInvalidProbeReply
	}
}

// ExchangeProbe confirms a response from the workload via an already selected route.
func ExchangeProbe(conn net.Conn) error {
	var sent, received [probeSize]byte
	copy(sent[:], probePrefix[:])
	if _, err := rand.Read(sent[len(probePrefix):]); err != nil {
		return err
	}
	if n, err := conn.Write(sent[:]); err != nil {
		return err
	} else if n != len(sent) {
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
