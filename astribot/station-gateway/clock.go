package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sntp"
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
//   - an S1U whose phc2sys does not run (yet): nothing, a time daemon given
//     the server would contest the clock with phc2sys once that starts;
//   - another machine near the time service: its time daemon is given it;
//   - a machine further away: nothing, its own daemon is closer to public time.
const (
	timeName         = "time.rlark.internal"
	managementName   = "gateway.rlark.internal"
	clockPeriod      = 16 * time.Second
	clockLimitPPM    = 500.0
	clockMisses      = 3
	clockExchanges   = 4
	nearRoundTrip    = 20 * time.Millisecond
	preciseRoundTrip = 10 * time.Millisecond // a longer exchange queued on a busy link: its offset is off by up to half of it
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

// clockServo is a PI servo on the offset (hardware clock rate in ppm), with the gains of the Addon's clock container
// (s1u/clock/clock.py). They are low and critically damped: the clock is the grandmaster of the robot's PTP, and
// linuxptp's own gains (0.7 and 0.3) turn a millisecond of SNTP noise into a jump of its rate the robot reports as a fault.
type clockServo struct {
	Sum float64 `json:"sum"` // of the offsets, in seconds: the oscillator's learned rate
}

// frequency is the rate for a measurement (offset: how far this clock leads), which it learns from. Of a queued
// exchange only the part of the offset beyond half its round trip is proven, and only that steers.
func (s *clockServo) frequency(offset, roundTrip time.Duration) float64 {
	if half := roundTrip / 2; roundTrip > preciseRoundTrip {
		offset = max(offset-half, min(offset+half, 0))
	}
	if rate := s.rate(offset); rate > -clockLimitPPM && rate < clockLimitPPM { // no wind-up while the rate is at its limit
		s.Sum += offset.Seconds()
	}
	return s.rate(offset)
}

// rate is the rate at an offset; at none, the learned one, which a clock keeps while it is not measured.
func (s *clockServo) rate(offset time.Duration) float64 {
	proportional, integral := 0.05/clockPeriod.Seconds(), 0.05*0.05/4/clockPeriod.Seconds()
	return max(-clockLimitPPM, min(clockLimitPPM, -(proportional*offset.Seconds()+integral*s.Sum)*1e6))
}

// hardwareClockOf returns the PTP device (/dev/ptp*) for the -s interface of any phc2sys
// command line (NUL-separated arguments) in commands.
func hardwareClockOf(commands []string, glob func(string) ([]string, error)) string {
	for _, command := range commands {
		arguments := strings.Split(command, "\x00")
		if filepath.Base(arguments[0]) != "phc2sys" {
			continue
		}
		for i, link := range arguments[1:] {
			if arguments[i] != "-s" { // the argument before link
				continue
			}
			if found, _ := glob("/sys/class/net/" + link + "/device/ptp/ptp*"); len(found) > 0 {
				return "/dev/" + filepath.Base(found[0])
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
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return "give the time daemon its server: " + err.Error()
	}
	written, err := storeFile(path, []byte(content), 0644)
	if err != nil {
		return "give the time daemon its server: " + err.Error()
	}
	if written {
		if output, err := reload.CombinedOutput(); err != nil {
			_ = os.Remove(path) // written but not read: the next pass tries again
			return fmt.Sprintf("give the time daemon its server: %s: %v: %s", reload, err, strings.TrimSpace(string(output)))
		}
	}
	return "the time daemon follows " + server.String()
}

// clockRegime is what steers this machine's clock, as the comment at the top of the file lists them.
type clockRegime int

const (
	clockOfAddon        clockRegime = iota // an S1U RLark holds
	clockOfManyPhc2sys                     // a vendor-held S1U whose clock is contested
	clockOfVendor                          // a vendor-held S1U with one phc2sys
	clockOfStoppedRobot                    // an S1U without a phc2sys
	clockOfDaemon                          // another machine
)

func clockRegimeOf(device string, vendorHeld, contested, robot bool) clockRegime {
	switch {
	case device == "" && (vendorHeld || robot):
		return clockOfStoppedRobot
	case device == "":
		return clockOfDaemon
	case !vendorHeld:
		return clockOfAddon
	case contested:
		return clockOfManyPhc2sys
	}
	return clockOfVendor
}

// clockKeeper is what the rounds of keepClock share.
type clockKeeper struct {
	directory string      // where the learned rate is kept, and restart-owner
	servo     *clockServo // nil unless it steers trimmed
	trimmed   string      // the device servo steers
	misses    int         // measurements in a row without an answer
	near      int         // measurements in a row with a round trip within nearRoundTrip
	said      lastSaid
}

// keepClock holds the node's clock to the time service, every clockPeriod. The learned rate of a hardware clock is
// kept in the directory: relearning it after a restart takes the clock milliseconds off.
func keepClock(read func() *desired, directory string) {
	k := clockKeeper{directory: directory}
	for ; ; time.Sleep(clockPeriod) {
		commands := commandLines()
		writers := clockWriters(commands)
		clockContested.Store(writers > 1)
		if d := read(); d != nil {
			if server := timeServer(d); server.IsValid() {
				k.round(server, hardwareClockOf(commands, filepath.Glob), writers)
			}
		}
	}
}

func (k *clockKeeper) round(server netip.Addr, device string, writers int) {
	_, err := os.Stat(vendorMark)
	owner, _ := os.ReadFile(filepath.Join(k.directory, "restart-owner"))
	regime := clockRegimeOf(device, err == nil, writers > 1, strings.TrimSpace(string(owner)) == "s1u-robot")
	if k.servo != nil && device == "" {
		if err := setRate(k.trimmed, k.servo.rate(0)); err != nil {
			log.Printf("clock: leave %s at its learned rate: %v", k.trimmed, err)
		}
	}
	if regime != clockOfVendor {
		k.servo = nil
	}
	switch regime {
	case clockOfAddon:
		k.say("the hardware clock is the robot's Addon's")
	case clockOfManyPhc2sys:
		if err := setRate(device, 0); err != nil {
			k.say(fmt.Sprintf("set the rate of %s: %v", device, err))
			return
		}
		k.say(fmt.Sprintf("contested: %d phc2sys set the system clock; %s is left at its own rate", writers, device))
	case clockOfStoppedRobot:
		k.near = 0
		k.say("no phc2sys runs on this robot: its clock is left alone")
	case clockOfVendor:
		k.steer(device, server)
	case clockOfDaemon:
		k.guideDaemon(server)
	}
}

func (k *clockKeeper) say(state string) { k.said.say("clock: ", state) }

// measure asks the server and counts the measurements it did not answer.
func (k *clockKeeper) measure(server netip.Addr) (sntp.Sample, error) {
	sample, err := sntp.Measure(context.Background(), netip.AddrPortFrom(server, ntpPort).String(), clockExchanges)
	if err != nil {
		k.misses++
	} else {
		k.misses = 0
	}
	return sample, err
}

// steer sets the rate of the vendor's hardware clock by one measurement.
func (k *clockKeeper) steer(device string, server netip.Addr) {
	servoPath := filepath.Join(k.directory, "clock-servo.json")
	if k.servo == nil {
		k.servo, k.trimmed = &clockServo{}, device
		if data, err := os.ReadFile(servoPath); err == nil {
			_ = json.Unmarshal(data, k.servo)
		}
	}
	sample, err := k.measure(server)
	if err != nil {
		if k.misses < clockMisses {
			return
		}
		state := fmt.Sprintf("%s does not answer", server)
		// A rate that was making up an offset must not go on unwatched.
		if err := setRate(device, k.servo.rate(0)); err != nil {
			state = fmt.Sprintf("%s; set the rate of %s: %v", state, device, err)
		}
		k.say(state)
		return
	}
	if err := setRate(device, k.servo.frequency(-sample.Offset, sample.RoundTrip)); err != nil {
		k.say(fmt.Sprintf("set the rate of %s: %v", device, err))
		return
	}
	data, _ := json.Marshal(k.servo)
	if err := replaceFile(servoPath, bytes.NewReader(data), 0644); err != nil {
		k.say(fmt.Sprintf("keep the learned rate of %s: %v", device, err))
		return
	}
	k.say(fmt.Sprintf("the rate of %s is held to %s", device, server))
}

// guideDaemon gives the machine's time daemon the server once it has been near for clockMisses measurements.
func (k *clockKeeper) guideDaemon(server netip.Addr) {
	sample, err := k.measure(server)
	switch {
	case err != nil:
		if k.misses >= clockMisses {
			k.say(fmt.Sprintf("%s does not answer", server))
		}
		return
	case sample.RoundTrip > nearRoundTrip:
		k.near = 0
		return
	}
	if k.near++; k.near >= clockMisses {
		k.say(follow(server))
	}
}
