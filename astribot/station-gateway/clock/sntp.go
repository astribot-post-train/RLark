package clock

import (
	"encoding/binary"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sntp"
)

// Every gateway serves the site's time on its tunnel address (SNTP, RFC 4330):
// robots hold their clocks to a hub's (the s1u-robot Addon's timeSource). A
// hub cut off from public time still answers, with stratum 10, so that the
// site keeps one time.
const (
	ntpPort       = 123
	stratumSynced = 2
	stratumLocal  = 10
)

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
	binary.BigEndian.PutUint64(reply[16:24], sntp.Timestamp(received))
	copy(reply[24:32], request[40:48]) // the client's transmit time, as the originate time
	binary.BigEndian.PutUint64(reply[32:40], sntp.Timestamp(received))
	binary.BigEndian.PutUint64(reply[40:48], sntp.Timestamp(sent))
	return reply
}

func answer(conn *net.UDPConn, contested *atomic.Bool) {
	buffer := make([]byte, 512)
	for {
		n, client, err := conn.ReadFromUDP(buffer)
		if err != nil {
			return
		}
		received := time.Now()
		if reply := ntpReply(buffer[:n], received, time.Now(), sntp.ClockSynced(), contested.Load()); reply != nil {
			_, _ = conn.WriteToUDP(reply, client)
		}
	}
}

// serve keeps the time served on the node's tunnel address as the document has
// it, every 30 s.
func serve(latest func() *config.Desired, contested *atomic.Bool) {
	service := timeService{contested: contested}
	var said statelog.Last
	for ; ; time.Sleep(30 * time.Second) {
		at := ""
		if d := latest(); d != nil {
			at = net.JoinHostPort(d.Address.IP.String(), strconv.Itoa(ntpPort))
		}
		said.Say("", service.follow(at))
	}
}

type timeService struct {
	contested *atomic.Bool
	conn      *net.UDPConn // nil while there is no address, or it could not listen
}

// follow serves the time at the address, nowhere for "", and says how that is.
func (s *timeService) follow(at string) string {
	if s.conn != nil && s.conn.LocalAddr().String() != at {
		_ = s.conn.Close()
		s.conn = nil
	}
	if at == "" {
		return "no tunnel address yet"
	}
	if s.conn == nil {
		address, _ := net.ResolveUDPAddr("udp", at)
		conn, err := net.ListenUDP("udp", address)
		if err != nil {
			return "not serving the time at " + at + ": " + err.Error()
		}
		s.conn = conn
		go answer(conn, s.contested)
	}
	return "serving the time at " + at
}
