package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sntp"
)

// The node's clock is held to the time service its site names (timeName),
// else to the management plane's machine, and only by what already steers it:
//   - an S1U its vendor holds (vendor phc2sys following a NIC's hardware
//     clock): that hardware clock's rate, within clockLimitPPM, never a jump;
//   - an S1U where more than one phc2sys sets the system clock (contested):
//     it saws by tens of ms, so nothing is measured, a vendor-held hardware
//     clock runs at its own rate, and the time served here is unsynchronised;
//   - an S1U RLark holds: nothing, its Addon's clock container steers it;
//   - an S1U whose phc2sys does not run (yet): nothing, a time daemon given
//     the server would contest the clock with phc2sys once that starts;
//   - another machine near the time service: its time daemon is given it;
//   - a machine further away: nothing, its own daemon is closer to public time.
const (
	timeName       = "time.rlark.internal"
	managementName = "gateway.rlark.internal"
	clockPeriod    = 16 * time.Second
	clockMisses    = 3
	clockExchanges = 4
	nearRoundTrip  = 20 * time.Millisecond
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
	said      statelog.Last
}

// keepClock holds the node's clock to the time service, every clockPeriod. The learned rate of a hardware clock is
// kept in the directory: relearning it after a restart takes the clock milliseconds off. contested is set for the time
// served here while more than one phc2sys sets this machine's clock.
func keepClock(read func() *desired, directory string, contested *atomic.Bool) {
	k := clockKeeper{directory: directory}
	for ; ; time.Sleep(clockPeriod) {
		commands := commandLines()
		writers := clockWriters(commands)
		contested.Store(writers > 1)
		if d := read(); d != nil {
			if server := timeServer(d); server.IsValid() {
				k.round(server, hardwareClockOf(commands, filepath.Glob), writers)
			}
		}
	}
}

func (k *clockKeeper) round(server netip.Addr, device string, writers int) {
	regime := clockRegimeOf(device, vendorHolds(), writers > 1, restartOwner(k.directory) == robotOwner)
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

func (k *clockKeeper) say(state string) { k.said.Say("clock: ", state) }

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
	if err := nodefile.Replace(servoPath, bytes.NewReader(data), 0644); err != nil {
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
	if k.near++; k.near < clockMisses {
		return
	}
	daemon, ok := runningTimeDaemon(server)
	if !ok {
		k.say("no time daemon runs here")
		return
	}
	if err := daemon.follow(); err != nil {
		k.say("give the time daemon its server: " + err.Error())
		return
	}
	k.say("the time daemon follows " + server.String())
}
