// Package clock holds the node's clock to its site's time and serves that time
// on the node's tunnel address.
package clock

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"net/netip"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/holder"
	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sntp"
)

// The node's clock is held to the time service its site names (timeName),
// else to the management plane's machine, and only by what already steers it:
//   - an S1U its vendor holds (vendor phc2sys following a NIC's hardware
//     clock): that hardware clock's rate, within limitPPM, never a jump;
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
	period         = 16 * time.Second
	misses         = 3
	exchanges      = 4
	nearRoundTrip  = 20 * time.Millisecond
)

// Document is what the node's configuration says at this moment: its tunnel
// address and the names it is given, neither before there is one.
type Document func() (address string, names []tunneldoc.HostName)

// Start serves the time and holds the node's clock to it from then on. The
// learned rate of a hardware clock is kept in the directory: relearning it
// after a restart takes the clock milliseconds off.
func Start(document Document, directory string) {
	// Whether more than one phc2sys sets this machine's clock: the time served here then says so.
	var contested atomic.Bool
	go serve(document, &contested)
	go hold(document, directory, &contested)
}

// timeServer is the time service's address; invalid where the names hold none, or on the machine that is it.
func timeServer(own string, names []tunneldoc.HostName) netip.Addr {
	addressOf := func(wanted string) string {
		for _, name := range names {
			if name.Name == wanted {
				return name.Address
			}
		}
		return ""
	}
	server := cmp.Or(addressOf(timeName), addressOf(managementName))
	if server == own {
		return netip.Addr{}
	}
	address, _ := netip.ParseAddr(server)
	return address
}

// regime is what steers this machine's clock, as the comment at the top of the file lists them.
type regime int

const (
	ofAddon        regime = iota // an S1U RLark holds
	ofManyPhc2sys                // a vendor-held S1U whose clock is contested
	ofVendor                     // a vendor-held S1U with one phc2sys
	ofStoppedRobot               // an S1U without a phc2sys
	ofDaemon                     // another machine
)

func regimeOf(device string, vendorHeld, contested, robot bool) regime {
	switch {
	case device == "" && (vendorHeld || robot):
		return ofStoppedRobot
	case device == "":
		return ofDaemon
	case !vendorHeld:
		return ofAddon
	case contested:
		return ofManyPhc2sys
	}
	return ofVendor
}

// keeper is what the rounds of hold share.
type keeper struct {
	directory  string // where the learned rate is kept, and restart-owner
	servo      *servo // nil unless it steers trimmed
	trimmed    string // the device servo steers
	unanswered int    // measurements in a row without an answer
	near       int    // measurements in a row with a round trip within nearRoundTrip
	said       statelog.Last
}

// hold holds the node's clock to the time service, every period.
func hold(document Document, directory string, contested *atomic.Bool) {
	k := keeper{directory: directory}
	for ; ; time.Sleep(period) {
		commands := commandLines()
		writers := clockWriters(commands)
		contested.Store(writers > 1)
		if server := timeServer(document()); server.IsValid() {
			k.round(server, hardwareClockOf(commands, filepath.Glob), writers)
		}
	}
}

func (k *keeper) round(server netip.Addr, device string, writers int) {
	steeredBy := regimeOf(device, holder.Vendor(), writers > 1, holder.RestartOwner(k.directory) == holder.Robot)
	if steeredBy != ofVendor {
		k.endServo(device)
	}
	switch steeredBy {
	case ofAddon:
		k.say("the hardware clock is the robot's Addon's")
	case ofManyPhc2sys:
		if err := setRate(device, 0); err != nil {
			k.sayRateFailed(device, err)
			return
		}
		k.say(fmt.Sprintf("contested: %d phc2sys set the system clock; %s is left at its own rate", writers, device))
	case ofStoppedRobot:
		k.near = 0
		k.say("no phc2sys runs on this robot: its clock is left alone")
	case ofVendor:
		k.steer(device, server)
	case ofDaemon:
		k.guideDaemon(server)
	}
}

func (k *keeper) say(state string) { k.said.Say("clock: ", state) }

func (k *keeper) sayRateFailed(device string, err error) {
	k.say(fmt.Sprintf("set the rate of %s: %v", device, err))
}

// measure asks the server and counts the measurements it did not answer.
func (k *keeper) measure(server netip.Addr) (sntp.Sample, error) {
	sample, err := sntp.Measure(context.Background(), netip.AddrPortFrom(server, ntpPort).String(), exchanges)
	if err != nil {
		k.unanswered++
	} else {
		k.unanswered = 0
	}
	return sample, err
}

// endServo stops steering. A clock no phc2sys follows any longer (no device)
// is left at its learned rate; one still followed is the Addon's to steer, or
// contested and set to its own.
func (k *keeper) endServo(device string) {
	if k.servo != nil && device == "" {
		if err := setRate(k.trimmed, k.servo.rate(0)); err != nil {
			log.Printf("clock: leave %s at its learned rate: %v", k.trimmed, err)
		}
	}
	k.servo = nil
}

// steer sets the rate of the vendor's hardware clock by one measurement.
func (k *keeper) steer(device string, server netip.Addr) {
	if k.servo == nil {
		k.servo, k.trimmed = readServo(k.directory), device
	}
	sample, err := k.measure(server)
	if err != nil {
		if k.unanswered >= misses {
			k.steerUnmeasured(device, server)
		}
		return
	}
	if err := setRate(device, k.servo.frequency(-sample.Offset, sample.RoundTrip)); err != nil {
		k.sayRateFailed(device, err)
		return
	}
	if err := k.servo.keep(k.directory); err != nil {
		k.say(fmt.Sprintf("keep the learned rate of %s: %v", device, err))
		return
	}
	k.say(fmt.Sprintf("the rate of %s is held to %s", device, server))
}

// steerUnmeasured leaves the clock at its learned rate: one that was making up
// an offset must not go on unwatched.
func (k *keeper) steerUnmeasured(device string, server netip.Addr) {
	state := fmt.Sprintf("%s does not answer", server)
	if err := setRate(device, k.servo.rate(0)); err != nil {
		state = fmt.Sprintf("%s; set the rate of %s: %v", state, device, err)
	}
	k.say(state)
}

// guideDaemon gives the machine's time daemon the server once it has been near for misses measurements.
func (k *keeper) guideDaemon(server netip.Addr) {
	sample, err := k.measure(server)
	switch {
	case err != nil:
		if k.unanswered >= misses {
			k.say(fmt.Sprintf("%s does not answer", server))
		}
		return
	case sample.RoundTrip > nearRoundTrip:
		k.near = 0
		return
	}
	if k.near++; k.near < misses {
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
