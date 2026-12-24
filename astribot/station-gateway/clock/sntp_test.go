package clock

import (
	"encoding/binary"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

const ntpEpoch = 2208988800 // seconds from 1900 to 1970

func TestTheSiteTimeIsAnsweredToClientsOnly(t *testing.T) {
	request := make([]byte, 48)
	request[0] = 0x23 // version 4, client
	binary.BigEndian.PutUint64(request[40:48], 0x1122334455667788)
	received := time.Unix(1795600000, 500_000_000)
	reply := ntpReply(request, received, received.Add(time.Millisecond), true, false)
	if reply[0] != 0x24 || reply[1] != stratumSynced || binary.BigEndian.Uint64(reply[24:32]) != 0x1122334455667788 {
		t.Fatalf("a server's answer with the client's version and its transmit time: % x", reply[:32])
	}
	if seconds := binary.BigEndian.Uint32(reply[32:36]); seconds != 1795600000+ntpEpoch || binary.BigEndian.Uint32(reply[36:40]) != 1<<31 {
		t.Fatalf("received at %d.%d", seconds, binary.BigEndian.Uint32(reply[36:40]))
	}
	if ntpReply(request, received, received, false, false)[1] != stratumLocal {
		t.Fatal("a hub off public time answers as the site's local time")
	}
	if got := ntpReply(request, received, received, true, true)[0]; got != 0xE4 {
		t.Fatalf("a contested clock is served as not synchronised: %x", got)
	}
	server := append([]byte{}, request...)
	server[0] = 0x24
	if ntpReply(server, received, received, true, false) != nil || ntpReply(request[:20], received, received, true, false) != nil {
		t.Fatal("only a client's full request is answered")
	}
}

func TestTheTimeIsServedOnTheTunnelAddress(t *testing.T) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	go answer(conn, &atomic.Bool{})
	client, err := net.DialUDP("udp", nil, conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	request := make([]byte, 48)
	request[0] = 0x23
	if _, err := client.Write(request); err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	reply := make([]byte, 64)
	n, err := client.Read(reply)
	served := time.Unix(int64(binary.BigEndian.Uint32(reply[40:44]))-ntpEpoch, 0)
	if err != nil || n != 48 || time.Since(served).Abs() > 2*time.Second {
		t.Fatalf("answer: %d bytes, %v, served %s", n, err, served)
	}
}

// The same address keeps its socket; none, or another one, closes it.
func TestTheServedTimeFollowsTheAddress(t *testing.T) {
	service := timeService{contested: &atomic.Bool{}}
	service.follow("127.0.0.1:0")
	first := service.conn
	at := first.LocalAddr().String()
	if said := service.follow(at); service.conn != first || said != "serving the time at "+at {
		t.Fatalf("the same address: %q", said)
	}
	if service.follow("127.0.0.2:0"); service.conn == first || first.Close() == nil {
		t.Fatal("another address left the first socket open")
	}
	if said := service.follow(""); service.conn != nil || said != "no tunnel address yet" {
		t.Fatalf("no address: %q", said)
	}
}
