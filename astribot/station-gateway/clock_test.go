package main

import (
	"context"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vishvananda/netlink"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sntp"
)

func TestTheTimeServerIsTheOneTheConfigurationNamesAndNeverThisNode(t *testing.T) {
	address, _ := netlink.ParseAddr("10.254.240.12/32")
	d := &desired{config: config{NodeConfig: tunneldoc.NodeConfig{Names: []tunneldoc.HostName{{Name: "gateway.rlark.internal", Address: "10.254.240.2"}, {Name: timeName, Address: "10.254.240.1"}}}}, address: address}
	if got := timeServer(d); got.String() != "10.254.240.1" {
		t.Fatal(got)
	}
	if got := timeServer(&desired{config: config{NodeConfig: tunneldoc.NodeConfig{Names: d.Names[:1]}}, address: address}); got.String() != "10.254.240.2" {
		t.Fatalf("a site that names no time service follows the management plane's machine: %s", got)
	}
	d.address, _ = netlink.ParseAddr("10.254.240.1/32")
	if got := timeServer(d); got.IsValid() {
		t.Fatalf("the time service follows itself: %s", got)
	}
}

func TestAClockAheadIsSlowedWithinItsLimitAndSettles(t *testing.T) {
	servo, offset := &clockServo{}, 1.0 // a second ahead
	for pass := range 1500 {
		rate := servo.frequency(time.Duration(offset*1e9), time.Millisecond)
		if rate > clockLimitPPM || rate < -clockLimitPPM {
			t.Fatalf("pass %d: %v ppm", pass, rate)
		}
		if pass == 0 && rate != -clockLimitPPM {
			t.Fatalf("a second ahead is made up at the limit: %v", rate)
		}
		offset += (rate + 20) * 1e-6 * clockPeriod.Seconds() // the oscillator is 20 ppm fast
	}
	if offset > 0.001 || offset < -0.001 {
		t.Fatalf("still %v s off", offset)
	}
	// One noisy measurement hardly moves the learned rate, and that rate is what an unmeasured clock keeps.
	if rate := servo.frequency(9*time.Millisecond, 9*time.Millisecond); rate < -60 || rate > -40 {
		t.Fatalf("9 ms of noise set %v ppm", rate)
	}
	if rate := servo.rate(0); rate < -25 || rate > -19 {
		t.Fatalf("the learned rate is %v ppm", rate)
	}
}

func TestAQueuedExchangeSteersOnlyByWhatItProves(t *testing.T) {
	for _, test := range []struct{ offset, roundTrip, proven time.Duration }{
		{300 * time.Millisecond, time.Second, 0},
		{-300 * time.Millisecond, time.Second, 0},
		{505 * time.Millisecond, time.Second, 5 * time.Millisecond},
		{-505 * time.Millisecond, time.Second, -5 * time.Millisecond},
		{4 * time.Millisecond, 8 * time.Millisecond, 4 * time.Millisecond},
	} {
		queued, proven := &clockServo{}, &clockServo{}
		if got, want := queued.frequency(test.offset, test.roundTrip), proven.frequency(test.proven, 0); got != want || queued.Sum != proven.Sum {
			t.Errorf("%v in %v: %v ppm, want %v", test.offset, test.roundTrip, got, want)
		}
	}
}

func TestTheHardwareClockIsTheOneTheVendorsPhc2sysFollows(t *testing.T) {
	glob := func(pattern string) ([]string, error) {
		if pattern == "/sys/class/net/enp3s0/device/ptp/ptp*" {
			return []string{"/sys/class/net/enp3s0/device/ptp/ptp1"}, nil
		}
		return nil, filepath.ErrBadPattern
	}
	if got := hardwareClockOf([]string{"/usr/sbin/ptp4l\x00-i\x00enp3s0\x00", "/usr/sbin/phc2sys\x00-s\x00enp3s0\x00-c\x00CLOCK_REALTIME\x00"}, glob); got != "/dev/ptp1" {
		t.Fatal(got)
	}
	if got := hardwareClockOf([]string{"/bin/sh\x00-s\x00enp3s0\x00"}, glob); got != "" {
		t.Fatal(got)
	}
}

func TestOnlyThePhc2sysThatSetTheSystemClockContestIt(t *testing.T) {
	vendor := "/usr/sbin/phc2sys\x00-s\x00enp2s0\x00-c\x00CLOCK_REALTIME\x00-O\x000\x00"
	others := []string{
		"sudo\x00-S\x00phc2sys\x00-s\x00enp2s0\x00-c\x00CLOCK_REALTIME\x00",
		"/usr/sbin/ptp4l\x00-i\x00enp2s0\x00",
		"phc2sys\x00-s\x00CLOCK_REALTIME\x00-c\x00enp2s0\x00", // the other way: the NIC's clock follows
	}
	if got := clockWriters(append(others, vendor)); got != 1 {
		t.Fatal(got)
	}
	if got := clockWriters(append(others, vendor, vendor)); got != 2 {
		t.Fatal(got)
	}
}

func TestAClockIsMeasuredAgainstTheTimeService(t *testing.T) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	go serveTime(conn, &atomic.Bool{})
	sample, err := sntp.Measure(context.Background(), conn.LocalAddr().String(), clockExchanges)
	if err != nil || sample.Offset.Abs() > 20*time.Millisecond || sample.RoundTrip > 100*time.Millisecond {
		t.Fatal(sample, err)
	}
}

func TestTheClockIsSteeredOnlyByWhatAlreadyHoldsIt(t *testing.T) {
	const device = "/dev/ptp0"
	for _, c := range []struct {
		device                       string
		vendorHeld, contested, robot bool
		want                         clockRegime
	}{
		{device, false, false, true, clockOfAddon},
		{device, false, true, true, clockOfAddon},
		{device, true, true, true, clockOfManyPhc2sys},
		{device, true, false, true, clockOfVendor},
		{"", true, false, false, clockOfStoppedRobot},
		{"", false, false, true, clockOfStoppedRobot},
		{"", false, false, false, clockOfDaemon},
	} {
		if got := clockRegimeOf(c.device, c.vendorHeld, c.contested, c.robot); got != c.want {
			t.Errorf("%+v: regime %d", c, got)
		}
	}
}
