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

// The node's clock is held to the time service its site names (timeName),
// else to the management plane's machine, and only by what already steers it:
//   - an S1U its vendor holds (vendor phc2sys following a NIC's hardware
//     clock): that hardware clock's rate, within clockLimitPPM, never a jump;
//   - an S1U where more than one phc2sys sets the system clock (clockContested):
//     it saws by tens of ms, so nothing is measured, a vendor-held hardware
//     clock runs at its own rate, and the time served here is unsynchronised;
//   - an S1U RLark holds: nothing, its Addon's clock container steers it;
//   - another machine near the time service: its time daemon is given it;
//   - a machine further away: nothing, its own daemon is closer to public time.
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

// timeServer is the address of the time service in the node's configuration; invalid where it
// names none, or on the machine that is it.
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
			if err != nil || n >= 48 && string(reply[24:32]) == string(request[40:]) {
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

// clockServo is a PI servo on the offset (hardware clock rate in ppm), using linuxptp's gains
// (0.7 and 0.3 per period), matching the Addon's clock container (s1u/clock/clock.py).
type clockServo struct{ sum float64 }

func (s *clockServo) frequency(offset time.Duration) float64 {
	proportional, integral := 0.7/clockPeriod.Seconds(), 0.3/clockPeriod.Seconds()
	ppm := func() float64 { return -(proportional*offset.Seconds() + integral*s.sum) * 1e6 }
	if rate := ppm(); rate > -clockLimitPPM && rate < clockLimitPPM { // no wind-up while the rate is at its limit
		s.sum += offset.Seconds()
	}
	return max(-clockLimitPPM, min(clockLimitPPM, ppm()))
}

// hardwareClockOf returns the PTP device (/dev/ptp*) for the -s interface of any phc2sys
// command line (NUL-separated arguments) in commands.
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

// clockWriters is how many phc2sys among these command lines set the system
// clock. The sudo that started one carries its arguments too; only argv[0]
// tells them apart.
func clockWriters(commands []string) int {
	writers := 0
	for _, command := range commands {
		name, rest, _ := strings.Cut(command, "\x00")
		if filepath.Base(name) == "phc2sys" && strings.Contains("\x00"+rest, "\x00-c\x00CLOCK_REALTIME\x00") {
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

// follow gives the machine's time daemon the server, in a file of its own,
// has it read it and says how that went. A machine that runs neither daemon is
// left as it is. The daemon asks often: left to itself timesyncd takes its
// interval up to half an hour as soon as it is near, where its loop swings
// tens of milliseconds either way.
func follow(server netip.Addr) string {
	active := func(unit string) bool { return exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil }
	var path, content string
	var reload *exec.Cmd
	switch {
	case active("chrony") || active("chronyd"):
		path, reload = chronySourceFile, exec.Command("chronyc", "reload", "sources")
		content = fmt.Sprintf("server %s iburst prefer trust minpoll 4 maxpoll 5\n", server)
	case active("systemd-timesyncd"):
		path, reload = timesyncdDropIn, exec.Command("systemctl", "restart", "systemd-timesyncd")
		content = fmt.Sprintf("[Time]\nNTP=%s\nPollIntervalMinSec=16\nPollIntervalMaxSec=32\n", server)
	default:
		return "no time daemon runs here"
	}
	if current, _ := os.ReadFile(path); string(current) != content {
		err := os.MkdirAll(filepath.Dir(path), 0755)
		if err == nil {
			err = replaceFile(path, strings.NewReader(content), 0644)
		}
		if err != nil {
			return "give the time daemon its server: " + err.Error()
		}
		if output, err := reload.CombinedOutput(); err != nil {
			return fmt.Sprintf("give the time daemon its server: %s: %v: %s", reload, err, strings.TrimSpace(string(output)))
		}
	}
	return "the time daemon follows " + server.String()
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
				say(follow(server))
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
