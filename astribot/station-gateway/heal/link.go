package heal

import (
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/wireguard"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// link is the file (link.json beside the node's key, kept across restarts):
// the record Station API is given, and what only this machine reads.
type link struct {
	// RLark is when Station API last answered this node (0: not since
	// this program started).
	RLark int64 `json:"rlark,omitempty"`
	nodeapi.Link
}

// repair is a step an outage takes, each once except the restart.
type repair string

// The repairs, the states of the tunnel, and what else the record notes.
const (
	stepUplink    repair = "uplink"
	stepWireguard repair = "wireguard"
	stepRestart   repair = "restart"

	stateUp   = "up"
	stateDown = "down"
	recovered = "recovered"
	rlark     = "rlark"
	unowned   = "unowned"
)

// observe takes whether a dialled peer answered within HandshakeAge; a node
// that dials no one is never down.
func (l *link) observe(answered bool, now time.Time) {
	if !answered {
		if l.State != stateDown {
			l.State, l.Since, l.Done = stateDown, now.Unix(), nil
			l.record(now, stateDown, fmt.Sprintf("no peer this node dials has answered for %s", wireguard.HandshakeAge))
		}
		return
	}
	if l.State == stateDown {
		l.record(now, recovered, fmt.Sprintf("the tunnel answers again after %s", time.Duration(now.Unix()-l.Since)*time.Second))
		l.State, l.Since, l.Done = stateUp, now.Unix(), nil
	}
	if now.Unix()-l.Since >= int64(settled/time.Second) {
		l.Restarts = 0
	}
}

// step is what the outage calls for now, "" for nothing.
func (l *link) step(now time.Time) repair {
	if l.State != stateDown {
		return ""
	}
	elapsed := now.Sub(time.Unix(l.Since, 0))
	switch {
	case !l.did(stepUplink):
		return stepUplink
	case elapsed >= tunnelAfter && !l.did(stepWireguard):
		return stepWireguard
	case elapsed >= restartAfter && l.restartDue(now):
		return stepRestart
	}
	return ""
}

func (l *link) did(step repair) bool { return slices.Contains(l.Done, string(step)) }

// restartDue is whether to ask for a restart: of its owner whenever the wait
// is over, of a machine without one once, for the record.
func (l *link) restartDue(now time.Time) bool {
	if l.RestartOwner == "" {
		return !l.did(stepRestart)
	}
	return l.Restart == nil || now.Sub(time.Unix(l.Restart.At, 0)) >= l.restartWait()
}

// noteStationAPI keeps what the node knows of Station API: answered at reached (zero:
// not yet), asked at all (a node without station-api.json is not).
func (l *link) noteStationAPI(asked bool, reached, now, started time.Time) {
	if !asked {
		return
	}
	last := started
	if !reached.IsZero() {
		l.RLark, last = reached.Unix(), reached
	}
	lost := now.Sub(last) > wireguard.HandshakeAge
	switch {
	case lost && !l.RLarkLost:
		l.record(now, rlark, fmt.Sprintf("Station API has not answered for %s", wireguard.HandshakeAge))
	case !lost && l.RLarkLost:
		l.record(now, rlark, "Station API answers again")
	}
	l.RLarkLost = lost
}

// restartWait is how long after the last restart asked for another may be.
func (l *link) restartWait() time.Duration {
	if l.Restarts == 0 {
		return 0
	}
	return restartFirst << min(l.Restarts-1, restartDoubled)
}

func (l *link) record(now time.Time, what, result string) {
	log.Printf("link: %s: %s", what, result)
	l.Actions = append(l.Actions, nodeapi.LinkAction{At: now.Unix(), Step: what, Result: result})
	l.Actions = l.Actions[max(0, len(l.Actions)-nodeapi.MaxLinkActions):]
}
