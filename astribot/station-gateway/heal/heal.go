// Package heal has the node heal its own tunnel, whether or not RLark still sees it.
package heal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net"
	neturl "net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/holder"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station-gateway/wireguard"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// The tunnel is down when the peer on the way to Station API has not answered
// for HandshakeAge; with no such peer, when none that the node dials has.
// Station API silent over a tunnel that answers is only recorded: a restarting
// control plane must not restart every robot of the site.
//
// An outage takes these steps, in this order:
//   - the uplink is taken up again if it lost its address or route, and left
//     alone otherwise, so that a GPU node's training does not feel it;
//   - after tunnelAfter the WireGuard device is made anew;
//   - after restartAfter a restart is asked for in link.json, never done here:
//     what restart-owner beside it names does it safely (s1u-robot's tuner), a
//     person where nothing is named. Each restart that did not bring the tunnel
//     back for good doubles the wait for the next: the robots of a site whose
//     network is gone do not keep restarting.
const (
	tunnelAfter    = time.Minute
	restartAfter   = 3 * time.Minute
	restartFirst   = 15 * time.Minute // the wait after the first restart, doubled after each
	restartDoubled = 4                // times at most: 4 hours
	settled        = 30 * time.Minute // up this long: the restarts before are forgotten
)

// Healer keeps link.json and takes its steps.
type Healer struct {
	Path    string
	api     *stationapi.Client
	started time.Time
	tunnel  *wireguard.Interface
	link
}

func New(path string, api *stationapi.Client, tunnel *wireguard.Interface, now time.Time) *Healer {
	h := &Healer{Path: path, api: api, tunnel: tunnel, started: now, link: link{Link: nodeapi.Link{State: stateUp, Since: now.Unix()}}}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &h.link); err != nil {
			log.Printf("link: %s is unreadable, starting afresh: %v", path, err)
		}
	}
	return h
}

// Pass reads the tunnel and takes the step it calls for. current is nil when
// the device is not there.
func (h *Healer) Pass(d *config.Desired, current *wgtypes.Device, now time.Time) {
	dialled := d.Dialled()
	if len(dialled) == 0 || now.Sub(h.started) < nodeapi.HandshakeAge {
		return // a hub, or too soon after this program started to tell
	}
	hub := dialled[0].Endpoint.IP
	uplink := wholeUplink(hub)
	h.look(d, current, uplink, now)
	if step := h.step(now); step != "" {
		h.perform(step, d.Interface, uplinkKept(uplink, hub), now)
	}
	data, _ := json.Marshal(h.link)
	if err := nodefile.Replace(h.Path, bytes.NewReader(data), 0644); err != nil {
		log.Printf("link: keep %s: %v", h.Path, err)
	}
}

// look brings the record up to what the node sees now. uplink is the one that
// is whole, "" when it is not: whole and answered over, it is the one remembered.
func (h *Healer) look(d *config.Desired, current *wgtypes.Device, uplink string, now time.Time) {
	url, reached := h.api.LastAsked()
	h.noteStationAPI(url != "", reached, now, h.started)
	answered := current != nil && tunnelAnswers(d, current, url, now)
	if uplink != "" && answered {
		h.Uplink = uplink
	}
	h.RestartOwner = holder.RestartOwner(filepath.Dir(h.Path))
	h.observe(answered, now)
}

// tunnelAnswers is whether the peer on the way to Station API at url has
// answered within HandshakeAge; any peer the node dials when none is.
func tunnelAnswers(d *config.Desired, current *wgtypes.Device, url string, now time.Time) bool {
	onTheWay, known := peerTo(url, d)
	return slices.ContainsFunc(current.Peers, func(p wgtypes.Peer) bool {
		watched := d.Dials(p.PublicKey)
		if known {
			watched = p.PublicKey == onTheWay
		}
		return watched && wireguard.Answers(p, now)
	})
}

// perform does the step, or asks for it, and records what came of it.
// keepUplink, when not "", is why the uplink is not taken up again.
func (h *Healer) perform(step repair, device, keepUplink string, now time.Time) {
	switch step {
	case stepUplink:
		result := "skipped: " + keepUplink
		if keepUplink == "" {
			result = uplinkAgain(h.Uplink)
		}
		h.record(now, string(step), result)
	case stepWireguard:
		result := device + " removed, made anew by this pass"
		if err := h.tunnel.Remove(device); err != nil {
			result = err.Error()
		}
		h.record(now, string(step), result)
	case stepRestart:
		if h.RestartOwner == "" {
			h.record(now, unowned, "nothing on this machine owns its restart (restart-owner); a person restarts it if it needs one")
		} else {
			h.askRestart(now)
		}
	}
	h.Done = append(h.Done, string(step))
}

func (h *Healer) askRestart(now time.Time) {
	h.Restarts++
	id := 1
	if h.Restart != nil {
		id = h.Restart.ID + 1
	}
	since := time.Unix(h.Since, 0).UTC().Format(time.RFC3339)
	h.Restart = &nodeapi.LinkRestart{ID: id, At: now.Unix(), Why: "the tunnel has not answered since " + since}
	h.record(now, string(stepRestart), fmt.Sprintf("restart %d asked of %s (the next no sooner than %s later)",
		id, h.RestartOwner, h.restartWait()))
}

// peerTo is the peer whose allowed addresses hold Station API's.
func peerTo(url string, d *config.Desired) (wgtypes.Key, bool) {
	parsed, err := neturl.Parse(url)
	if err != nil || parsed.Hostname() == "" {
		return wgtypes.Key{}, false
	}
	addresses, err := net.LookupIP(parsed.Hostname())
	if err != nil {
		return wgtypes.Key{}, false
	}
	for _, p := range d.Peers {
		for _, allowed := range p.AllowedIPs {
			if slices.ContainsFunc(addresses, allowed.Contains) {
				return p.PublicKey, true
			}
		}
	}
	return wgtypes.Key{}, false
}
