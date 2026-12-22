package main

import (
	"encoding/binary"
	"errors"
	"net"
	"strconv"
	"syscall"
	"time"
)

// Every gateway serves the site's time on its tunnel address (SNTP, RFC 4330):
// robots hold their clocks to a hub's (the s1u-robot Addon's timeSource). A
// hub cut off from public time still answers, with stratum 10, so that the
// site keeps one time.
const (
	ntpPort       = 123
	ntpEpoch      = 2208988800 // seconds from 1900 to 1970
	stratumSynced = 2
	stratumLocal  = 10
	staUnsync     = 0x0040 // adjtimex status: the kernel's clock is not synchronised
)

func ntpTime(t time.Time) uint64 {
	return uint64(t.Unix()+ntpEpoch)<<32 | uint64(t.Nanosecond())<<32/1e9
}

// ntpReply answers one client request (mode 3) received at received, or nil
// for anything else. A contested clock is answered with leap indicator 3
// (RFC 5905: not synchronised), which station-controller does not take for a
// measurement.
func ntpReply(request []byte, received, sent time.Time, synced, contested bool) []byte {
	if len(request) < 48 || request[0]&7 != 3 {
		return nil
	}
	reply := make([]byte, 48)
	stratum := byte(stratumSynced)
	if !synced {
		stratum = stratumLocal
	}
	reply[0] = request[0]&0x38 | 4                           // no leap second, the client's version, server mode
	reply[1], reply[2], reply[3] = stratum, request[2], 0xEC // poll as asked, precision about 60 ns
	if contested {
		reply[0] |= 3 << 6
	}
	copy(reply[12:16], "SITE")
	binary.BigEndian.PutUint64(reply[16:24], ntpTime(received))
	copy(reply[24:32], request[40:48]) // the client's transmit time, as the originate time
	binary.BigEndian.PutUint64(reply[32:40], ntpTime(received))
	binary.BigEndian.PutUint64(reply[40:48], ntpTime(sent))
	return reply
}

// measureClock returns how far this clock leads the server's, from the shortest round trip.
func measureClock(server string) (offset, roundTrip time.Duration, err error) {
	connection, err := net.DialTimeout("udp", server, time.Second)
	if err != nil {
		return 0, 0, err
	}
	defer connection.Close()
	answered := false
	for range 4 {
		request, reply := make([]byte, 48), make([]byte, 64)
		request[0] = 0x23 // version 4, client
		sent := time.Now()
		binary.BigEndian.PutUint64(request[40:], ntpTime(sent))
		if _, err = connection.Write(request); err != nil {
			continue
		}
		_ = connection.SetReadDeadline(sent.Add(time.Second))
		for {
			var n int
			n, err = connection.Read(reply)
			answersThis := n >= 48 && string(reply[24:32]) == string(request[40:])
			if err != nil || answersThis {
				break // anything else is a late answer to an earlier exchange
			}
		}
		received := time.Now()
		if err != nil {
			continue
		}
		there, back := instantOf(reply[32:40]), instantOf(reply[40:48])
		if trip := received.Sub(sent) - back.Sub(there); !answered || trip < roundTrip {
			offset, roundTrip, answered = (sent.Sub(there)+received.Sub(back))/2, trip, true
		}
	}
	if !answered {
		return 0, 0, errors.Join(errors.New("no answer"), err)
	}
	return offset, roundTrip, nil
}

func instantOf(field []byte) time.Time {
	seconds, fraction := binary.BigEndian.Uint32(field), binary.BigEndian.Uint32(field[4:])
	return time.Unix(int64(seconds)-ntpEpoch, int64(uint64(fraction)*1e9>>32))
}

func clockSynced() bool {
	var timex syscall.Timex
	state, err := syscall.Adjtimex(&timex)
	return err == nil && state != 5 /* TIME_ERROR */ && timex.Status&staUnsync == 0
}

func serveTime(conn *net.UDPConn) {
	buffer := make([]byte, 512)
	for {
		n, client, err := conn.ReadFromUDP(buffer)
		if err != nil {
			return
		}
		received := time.Now()
		if reply := ntpReply(buffer[:n], received, time.Now(), clockSynced(), clockContested.Load()); reply != nil {
			_, _ = conn.WriteToUDP(reply, client)
		}
	}
}

// timeService keeps the time served on the node's tunnel address as the
// configuration names it, every 30 s.
func timeService(read func() *desired) {
	var conn *net.UDPConn
	var said lastSaid
	for ; ; time.Sleep(30 * time.Second) {
		at := ""
		if d := read(); d != nil {
			at = net.JoinHostPort(d.address.IP.String(), strconv.Itoa(ntpPort))
		}
		if conn != nil && conn.LocalAddr().String() == at {
			continue
		}
		if conn != nil {
			_ = conn.Close()
			conn = nil
		}
		state := "no tunnel address yet"
		if at != "" {
			address, _ := net.ResolveUDPAddr("udp", at)
			opened, err := net.ListenUDP("udp", address)
			if err != nil {
				state = "not serving the time at " + at + ": " + err.Error()
			} else {
				conn, state = opened, "serving the time at "+at
				go serveTime(opened)
			}
		}
		said.say("", state)
	}
}
