package main

import (
	"fmt"
	"log"
	"slices"
	"time"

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

// The steps an outage takes, each once except the restart.
const (
	stepUplink    = "uplink"
	stepWireguard = "wireguard"
	stepRestart   = "restart"
)

// observe takes whether a dialled peer answered within handshakeAge; a node
// that dials no one is never down.
func (l *link) observe(answered bool, now time.Time) {
	if !answered {
		if l.State != "down" {
			l.State, l.Since, l.Done = "down", now.Unix(), nil
			l.record(now, "down", fmt.Sprintf("no peer this node dials has answered for %s", handshakeAge))
		}
		return
	}
	if l.State == "down" {
		l.record(now, "recovered", fmt.Sprintf("the tunnel answers again after %s", time.Duration(now.Unix()-l.Since)*time.Second))
	}
	if l.State != "up" {
		l.State, l.Since, l.Done = "up", now.Unix(), nil
	}
	if now.Unix()-l.Since >= int64(healSettled/time.Second) {
		l.Restarts = 0
	}
}

// step is what the outage calls for now, "" for nothing.
func (l *link) step(now time.Time) string {
	if l.State != "down" {
		return ""
	}
	elapsed := now.Sub(time.Unix(l.Since, 0))
	switch {
	case !slices.Contains(l.Done, stepUplink):
		return stepUplink
	case elapsed >= healTunnelAfter && !slices.Contains(l.Done, stepWireguard):
		return stepWireguard
	case elapsed >= healRestartAfter && l.restartDue(now):
		return stepRestart
	}
	return ""
}

// restartDue is whether to ask for a restart: of its owner whenever the wait
// is over, of a machine without one once, for the record.
func (l *link) restartDue(now time.Time) bool {
	if l.RestartOwner == "" {
		return !slices.Contains(l.Done, stepRestart)
	}
	return l.Restart == nil || now.Sub(time.Unix(l.Restart.At, 0)) >= l.restartWait()
}

// noteStationAPI keeps what the node knows of Station API: answered at reached (zero:
// not yet), asked at all (a node without station-api.json is not).
func (l *link) noteStationAPI(asked bool, reached, now, started time.Time) {
	if !asked {
		return
	}
	if !reached.IsZero() {
		l.RLark = reached.Unix()
	}
	last := started
	if reached.After(started) {
		last = reached
	}
	lost := now.Sub(last) > handshakeAge
	switch {
	case lost && !l.RLarkLost:
		l.record(now, "rlark", fmt.Sprintf("Station API has not answered for %s", handshakeAge))
	case !lost && l.RLarkLost:
		l.record(now, "rlark", "Station API answers again")
	}
	l.RLarkLost = lost
}

// restartWait is how long after the last restart asked for another may be.
func (l *link) restartWait() time.Duration {
	if l.Restarts == 0 {
		return 0
	}
	// The shift is bounded too: restarts are counted without end, and a wait
	// that overflowed would ask for one with every pass.
	return min(healRestartFirst<<min(l.Restarts-1, 4), healRestartLast)
}

func (l *link) record(now time.Time, step, result string) {
	log.Printf("link: %s: %s", step, result)
	l.Actions = append(l.Actions, nodeapi.LinkAction{At: now.Unix(), Step: step, Result: result})
	l.Actions = l.Actions[max(0, len(l.Actions)-nodeapi.MaxLinkActions):]
}
