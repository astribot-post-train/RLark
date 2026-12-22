// Package sntp measures a clock over SNTP (RFC 4330): a node measures its
// site's time service, station-controller every node's station-gateway. The
// standard library is all it needs, so it is part of the gateway's module.
package sntp

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"syscall"
	"time"
)

const (
	epoch              = 2208988800 // seconds from 1900 to 1970
	leapUnsynchronised = 3          // RFC 5905's leap indicator of a clock that is not synchronised
)

// Sample is a server's clock against this machine's: how far it is ahead, and
// the round trip of the exchange that says so.
type Sample struct {
	Offset, RoundTrip time.Duration
	// Unsynchronised is whether the server said so in any of its answers.
	Unsynchronised bool
}

// Measure asks the server (host:port) its time in a number of exchanges and
// returns the one with the shortest round trip.
func Measure(ctx context.Context, server string, exchanges int) (Sample, error) {
	connection, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "udp", server)
	if err != nil {
		return Sample{}, fmt.Errorf("ask %s its time: %w", server, err)
	}
	defer func() { _ = connection.Close() }()
	best, answered, unsynchronised := Sample{}, false, false
	for range exchanges {
		sample, err := exchange(connection)
		if err != nil {
			continue
		}
		unsynchronised = unsynchronised || sample.Unsynchronised
		if !answered || sample.RoundTrip < best.RoundTrip {
			best, answered = sample, true
		}
	}
	if !answered {
		return Sample{}, fmt.Errorf("no answer from the time service at %s", server)
	}
	best.Unsynchronised = unsynchronised
	return best, nil
}

// exchange is one question and its answer, waited for a second.
func exchange(connection net.Conn) (Sample, error) {
	request, reply := make([]byte, 48), make([]byte, 64)
	request[0] = 0x23 // version 4, client
	sent := time.Now()
	binary.BigEndian.PutUint64(request[40:], Timestamp(sent))
	if _, err := connection.Write(request); err != nil {
		return Sample{}, err
	}
	_ = connection.SetReadDeadline(sent.Add(time.Second))
	for {
		n, err := connection.Read(reply)
		if err != nil {
			return Sample{}, err
		}
		if n >= 48 && string(reply[24:32]) == string(request[40:]) {
			break // anything else is a late answer to an earlier exchange
		}
	}
	received := time.Now()
	there, back := instant(reply[32:40]), instant(reply[40:48])
	return Sample{
		Offset:         (there.Sub(sent) + back.Sub(received)) / 2,
		RoundTrip:      received.Sub(sent) - back.Sub(there),
		Unsynchronised: reply[0]>>6 == leapUnsynchronised,
	}, nil
}

// Timestamp is a time as NTP writes it: seconds since 1900 and their fraction.
func Timestamp(t time.Time) uint64 {
	return uint64(t.Unix()+epoch)<<32 | uint64(t.Nanosecond())<<32/1e9
}

func instant(field []byte) time.Time {
	seconds, fraction := binary.BigEndian.Uint32(field), binary.BigEndian.Uint32(field[4:])
	return time.Unix(int64(seconds)-epoch, int64(uint64(fraction)*1e9>>32))
}

// ClockSynced says whether the kernel holds this machine's clock synchronised.
func ClockSynced() bool {
	var timex syscall.Timex
	state, err := syscall.Adjtimex(&timex)
	return err == nil && state != 5 /* TIME_ERROR */ && timex.Status&0x0040 /* STA_UNSYNC */ == 0
}
