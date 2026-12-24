package utils

import (
	"fmt"
	"io"
	"net"
	"time"

	"github.com/go-logr/logr"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/xjasonlyu/tun2socks/v2/buffer"
)

const (
	// StreamDrainTimeout bounds connection drain after one direction completes.
	// It is not a timeout for ongoing bidirectional traffic.
	StreamDrainTimeout = 60 * time.Second
)

// CopyStream copies data from src to dst using a pooled relay buffer.
func CopyStream(dst, src io.ReadWriteCloser) error {
	var ret error
	buf := buffer.Get(buffer.RelayBufferSize)
	if buf == nil {
		_, ret = io.Copy(dst, src)
	} else {
		defer func() { _ = buffer.Put(buf) }()
		_, ret = io.CopyBuffer(dst, src, buf)
	}
	return ret
}

func halfCloseStream(dst, src io.ReadWriteCloser, direction string, logger *logr.Logger) {
	if cr, ok := src.(interface{ CloseRead() error }); ok {
		if err := cr.CloseRead(); err != nil && logger != nil {
			logger.V(1).Info("[PIPE] close read", "dir", direction, "err", err)
		}
	}
	if cw, ok := dst.(interface{ CloseWrite() error }); ok {
		if err := cw.CloseWrite(); err != nil && logger != nil {
			logger.V(1).Info("[PIPE] close write", "dir", direction, "err", err)
		}
	}
}

// RelayStreams copies data bidirectionally between two streams until both copy
// directions finish. When one direction finishes, it attempts to half-close
// that direction; if the other has not finished within StreamDrainTimeout, both
// streams are closed. Optional names identify the streams in diagnostic logs.
func RelayStreams(stream1, stream2 io.ReadWriteCloser, names ...string) {
	relayStreamsWithDrainTimeout(stream1, stream2, StreamDrainTimeout, names...)
}

func relayStreamsWithDrainTimeout(stream1, stream2 io.ReadWriteCloser, drainTimeout time.Duration, names ...string) {
	name1, name2 := "origin", "remote"
	if len(names) >= 2 {
		name1, name2 = names[0], names[1]
	}

	logger := log.GetLogger()
	done := make(chan struct{}, 2)
	relay := func(dst, src io.ReadWriteCloser, direction string) {
		relayStream(dst, src, direction, &logger)
		done <- struct{}{}
	}
	go relay(stream2, stream1, "from_"+name1+"_to_"+name2)
	go relay(stream1, stream2, "from_"+name2+"_to_"+name1)
	<-done
	// smux sends the same FIN for Close and CloseWrite and drops data for a closed stream without a window
	// update, so a copy writing to a peer that closed can block forever; a stream without deadlines (an SSH
	// channel) cannot bound its read either. Closing both ends whichever copy is still blocked.
	timer := time.AfterFunc(drainTimeout, func() {
		_ = stream1.Close()
		_ = stream2.Close()
	})
	<-done
	timer.Stop()
}

func relayStream(dst, src io.ReadWriteCloser, direction string, logger *logr.Logger) {
	if err := CopyStream(dst, src); err != nil {
		logger.V(1).Info("[PIPE] stream copy error", "dir", direction, "err", err)
	}
	halfCloseStream(dst, src, direction, logger)
}

// RelayConnections copies data bidirectionally between two network connections.
// After either direction finishes, it sets read and write deadlines on both connections
// and waits for the opposite direction without half-closing either connection.
// If a connection cannot enforce a deadline, a joined timer closes only these
// stream connections at the same drain deadline, not their shared transport.
// Returned errors correspond to conn1 to conn2 and conn2 to conn1,
// respectively. Optional names identify the connections in returned errors.
func RelayConnections(conn1, conn2 net.Conn, names ...string) (error, error) {
	return relayConnectionsWithDrainTimeout(conn1, conn2, StreamDrainTimeout, names...)
}

func relayConnectionsWithDrainTimeout(conn1, conn2 net.Conn, drainTimeout time.Duration, names ...string) (error, error) {
	name1, name2 := "origin", "remote"
	if len(names) >= 2 {
		name1, name2 = names[0], names[1]
	}
	errors := make([]error, 2)
	sigch := make(chan struct{}, 2)
	go func() {
		if err := CopyStream(conn2, conn1); err != nil && err != io.EOF {
			errors[0] = fmt.Errorf("copy from %s to %s: %w", name1, name2, err)
		}
		sigch <- struct{}{}
	}()
	go func() {
		if err := CopyStream(conn1, conn2); err != nil && err != io.EOF {
			errors[1] = fmt.Errorf("copy from %s to %s: %w", name2, name1, err)
		}
		sigch <- struct{}{}
	}()
	<-sigch
	// Writes as well as reads: a copy blocked writing to a peer that closed without reading (a multiplexed
	// stream's window is never updated again) would otherwise hold both connections forever.
	deadline := time.Now().Add(drainTimeout)
	deadline1 := conn1.SetDeadline(deadline)
	deadline2 := conn2.SetDeadline(deadline)
	if deadline1 != nil || deadline2 != nil {
		// A net.Conn wrapper may expose deadlines which its SSH channel cannot
		// enforce. Close only the streams, never the multiplexed session.
		joined := make(chan struct{})
		timer := time.AfterFunc(time.Until(deadline), func() {
			defer close(joined)
			_ = conn1.Close()
			_ = conn2.Close()
		})
		defer func() {
			if !timer.Stop() {
				<-joined
			}
		}()
	}
	<-sigch
	return errors[0], errors[1]
}
