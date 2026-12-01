package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// The node's clock, held to the time service its site names (timeName), else to the management plane's machine. What steers a clock is the machine's
// own, and stays the only thing that does:
//   - an S1U its vendor holds (its mark in use, the vendor's phc2sys making the system clock follow a NIC's hardware
//     clock): the hardware clock's rate, within clockLimitPPM, never a jump, whatever the robot does;
//   - an S1U on which more than one phc2sys sets the system clock (the vendor's start script has no lock): it saws by tens
//     of ms and any measurement of it is an alias, so nothing is measured, the hardware clock runs at its own rate where
//     the vendor holds the robot, and the time served here says it is not synchronised (clockContested);
//   - an S1U RLark holds: nothing here, its Addon's clock container has the hardware clock;
//   - any other machine on the time service's own network: its time daemon is given that service as its server;
//   - a machine further away: nothing, its own daemon is closer to public time than a measurement over that path.
const (
	timeName         = "time.rlark.internal"
	managementName   = "gateway.rlark.internal"
	clockPeriod      = 16 * time.Second
	clockLimitPPM    = 500.0
	clockMisses      = 3
	nearRoundTrip    = 20 * time.Millisecond
	vendorMark       = inUseDirectory + "/vendor"
	timesyncdDropIn  = "/run/systemd/timesyncd.conf.d/rlark.conf"
	chronySourceFile = "/etc/chrony/sources.d/rlark.sources"
)

// timeServer is the address of the time service in the node's configuration; invalid where it names none, and on the
// machine that is it.
func timeServer(d *desired) netip.Addr {
	for _, wanted := range []string{timeName, managementName} {
		for _, name := range d.Names {
			if name.Name != wanted {
				continue
			}
			if name.Address == d.address.IP.String() {
				return netip.Addr{}
			}
			address, _ := netip.ParseAddr(name.Address)
			return address
		}
	}
	return netip.Addr{}
}

// measureClock is how far this clock is ahead of the server's, from the exchange with the shortest round trip.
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
		var n int
		for n, err = connection.Read(reply); err == nil && (n < 48 || string(reply[24:32]) != string(request[40:])); n, err = connection.Read(reply) {
		} // a late answer to an earlier exchange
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

// clockServo is a PI servo on the offset: a hardware clock's rate in ppm. The gains are linuxptp's for this period
// (0.7 and 0.3 per period), as the Addon's clock container has them (s1u/clock/clock.py).
type clockServo struct{ sum float64 }

func (s *clockServo) frequency(offset time.Duration) float64 {
	proportional, integral := 0.7/clockPeriod.Seconds(), 0.3/clockPeriod.Seconds()
	ppm := func() float64 { return -(proportional*offset.Seconds() + integral*s.sum) * 1e6 }
	if rate := ppm(); rate > -clockLimitPPM && rate < clockLimitPPM { // no wind-up while the rate is at its limit
		s.sum += offset.Seconds()
	}
	return max(-clockLimitPPM, min(clockLimitPPM, ppm()))
}

// hardwareClockOf is the device of the hardware clock a phc2sys among these command lines (processes' arguments, each
// ended by a zero byte) makes the system clock follow: its -s interface's PTP clock.
func hardwareClockOf(commands []string, glob func(string) ([]string, error)) string {
	for _, command := range commands {
		arguments := strings.Split(command, "\x00")
		for i, argument := range arguments {
			if filepath.Base(arguments[0]) == "phc2sys" && argument == "-s" && i+1 < len(arguments) {
				if found, _ := glob("/sys/class/net/" + arguments[i+1] + "/device/ptp/ptp*"); len(found) > 0 {
					return "/dev/" + filepath.Base(found[0])
				}
			}
		}
	}
	return ""
}

// clockWriters is how many phc2sys among these command lines set the system clock. The sudo that started one carries its
// arguments too; only argv[0] tells them apart.
func clockWriters(commands []string) int {
	writers := 0
	for _, command := range commands {
		if name, rest, _ := strings.Cut(command, "\x00"); filepath.Base(name) == "phc2sys" && strings.Contains("\x00"+rest, "\x00-c\x00CLOCK_REALTIME\x00") {
			writers++
		}
	}
	return writers
}

// clockContested is whether more than one phc2sys sets this machine's clock, as keepClock last saw.
var clockContested atomic.Bool

func commandLines() []string {
	var commands []string
	paths, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, path := range paths {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			commands = append(commands, string(data))
		}
	}
	return commands
}

func setRate(device string, ppm float64) error {
	file, err := os.OpenFile(device, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	// A file descriptor's dynamic clock: ((~fd) << 3) | 3.
	_, err = unix.ClockAdjtime(int32(^int(file.Fd())<<3|3), &unix.Timex{Modes: unix.ADJ_FREQUENCY, Freq: int64(ppm * 65536)})
	return err
}

// follow gives the machine's time daemon the server, in a file of its own, and has it read it. A machine that runs
// neither daemon is left as it is. The daemon asks often: left to itself timesyncd takes its interval up to half an
// hour as soon as it is near, where its loop swings tens of milliseconds either way.
func follow(server netip.Addr) (string, error) {
	active := func(unit string) bool { return exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil }
	var path, content string
	var reload *exec.Cmd
	switch {
	case active("chrony") || active("chronyd"):
		path, content, reload = chronySourceFile, fmt.Sprintf("server %s iburst prefer trust minpoll 4 maxpoll 5\n", server), exec.Command("chronyc", "reload", "sources")
	case active("systemd-timesyncd"):
		path, content, reload = timesyncdDropIn, fmt.Sprintf("[Time]\nNTP=%s\nPollIntervalMinSec=16\nPollIntervalMaxSec=32\n", server), exec.Command("systemctl", "restart", "systemd-timesyncd")
	default:
		return "no time daemon runs here", nil
	}
	if current, _ := os.ReadFile(path); string(current) == content {
		return "the time daemon follows " + server.String(), nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return "", err
	}
	if err := replaceFile(path, strings.NewReader(content), 0644); err != nil {
		return "", err
	}
	if output, err := reload.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%s: %w: %s", reload, err, strings.TrimSpace(string(output)))
	}
	return "the time daemon follows " + server.String(), nil
}

// keepClock holds the node's clock to the time service, every clockPeriod.
func keepClock(read func() *desired) {
	var servo *clockServo
	rate, misses, near, said := 0.0, 0, 0, ""
	say := func(state string) {
		if state != said {
			said = state
			log.Printf("clock: %s", state)
		}
	}
	for ; ; time.Sleep(clockPeriod) {
		commands := commandLines()
		writers := clockWriters(commands)
		clockContested.Store(writers > 1)
		d := read()
		if d == nil {
			continue
		}
		server := timeServer(d)
		if !server.IsValid() {
			continue
		}
		_, err := os.Stat(vendorMark)
		held := err == nil
		device := hardwareClockOf(commands, filepath.Glob)
		if !held || device == "" {
			servo = nil
		}
		if device != "" && !held {
			say("the hardware clock is the robot's Addon's")
			continue
		}
		if device != "" && writers > 1 {
			servo, rate = nil, 0
			state := fmt.Sprintf("contested: %d phc2sys set the system clock; %s is left at its own rate", writers, device)
			if err := setRate(device, 0); err != nil {
				state = fmt.Sprintf("set the rate of %s: %v", device, err)
			}
			say(state)
			continue
		}
		offset, roundTrip, err := measureClock(netip.AddrPortFrom(server, ntpPort).String())
		if err != nil {
			// A rate that was making up an offset must not go on unwatched.
			if misses++; misses == clockMisses && servo != nil && (rate == clockLimitPPM || rate == -clockLimitPPM) {
				if err := setRate(device, 0); err == nil {
					servo, rate = nil, 0
				}
			}
			if misses >= clockMisses {
				say(fmt.Sprintf("%s does not answer", server))
			}
			continue
		}
		misses = 0
		if device == "" {
			if near++; roundTrip > nearRoundTrip {
				near = 0
			}
			if near >= clockMisses {
				state, err := follow(server)
				if err != nil {
					state = "give the time daemon its server: " + err.Error()
				}
				say(state)
			}
			continue
		}
		if servo == nil {
			servo = &clockServo{}
		}
		rate = servo.frequency(offset)
		if err := setRate(device, rate); err != nil {
			say(fmt.Sprintf("set the rate of %s: %v", device, err))
			continue
		}
		say(fmt.Sprintf("the rate of %s is held to %s", device, server))
	}
}
