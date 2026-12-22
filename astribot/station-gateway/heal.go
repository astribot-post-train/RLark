package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// The node heals its own tunnel, whether or not RLark still sees it. The
// tunnel is down when the peer on the way to Station API (else every peer the
// node dials) has not answered for handshakeAge; Station API silent over a
// tunnel that answers is only recorded, or a restarting control plane would
// restart every robot of the site. A down tunnel is worked up once per
// outage: the uplink taken up again when it lost its address or route (left
// alone otherwise, so a GPU node's training does not feel it), the WireGuard
// device made anew, and last a restart of the machine. The restart is asked
// for in link.json, never done: what restart-owner beside it names does it
// safely (s1u-robot's tuner); a machine without an owner is restarted by a
// person. Each restart that did not bring the tunnel back for good doubles
// the wait before the next, so a site whose network is gone does not keep
// its robots restarting.
const (
	healTunnelAfter  = time.Minute
	healRestartAfter = 3 * time.Minute
	healRestartFirst = 15 * time.Minute // the wait after the first restart, doubled after each
	healRestartLast  = 4 * time.Hour
	healSettled      = 30 * time.Minute // up this long: the restarts before are forgotten
	healActions      = 10
	inUseDirectory   = "/run/rlark/in-use"
)

type healAction struct {
	At     int64  `json:"at"`
	Step   string `json:"step"`
	Result string `json:"result"`
}

type restartRequest struct {
	ID  int    `json:"id"`
	At  int64  `json:"at"`
	Why string `json:"why"`
}

// link is the file (link.json beside the node's key, kept across restarts):
// the tunnel's state since when, the uplink it was last reached through,
// the steps taken in this outage, the restart asked for last, and the last
// actions. Times are Unix seconds.
type link struct {
	State string `json:"state"`
	// RLark is when Station API last answered this node (0: not since
	// this program started); RLarkLost, whether it has not for handshakeAge.
	RLark     int64  `json:"rlark,omitempty"`
	RLarkLost bool   `json:"rlarkLost,omitempty"`
	Since     int64  `json:"since"`
	Uplink    string `json:"uplink,omitempty"`
	// RestartOwner is what restart-owner beside the file names ("": nothing
	// on the machine restarts it), kept here so RLark knows it before an outage.
	RestartOwner string          `json:"restartOwner,omitempty"`
	Done         []string        `json:"done,omitempty"`
	Restarts     int             `json:"restarts"`
	Restart      *restartRequest `json:"restart,omitempty"`
	Actions      []healAction    `json:"actions"`
}

// next is the step the tunnel's state calls for now, "" for none. answered
// says whether a dialled peer answered within handshakeAge; a node that dials
// no one is never down. keepUplink, when not "", is why the uplink is not
// taken up again.
func (l *link) next(answered bool, now time.Time, keepUplink string) string {
	if answered {
		if l.State == "down" {
			l.record(now, "recovered", fmt.Sprintf("the tunnel answers again after %s", time.Duration(now.Unix()-l.Since)*time.Second))
		}
		if l.State != "up" {
			l.State, l.Since, l.Done = "up", now.Unix(), nil
		}
		if l.Restarts > 0 && now.Unix()-l.Since >= int64(healSettled/time.Second) {
			l.Restarts = 0
		}
		return ""
	}
	if l.State != "down" {
		l.State, l.Since, l.Done = "down", now.Unix(), nil
		l.record(now, "down", fmt.Sprintf("no peer this node dials has answered for %s", handshakeAge))
	}
	elapsed := now.Sub(time.Unix(l.Since, 0))
	switch {
	case !slices.Contains(l.Done, "uplink"):
		if keepUplink != "" {
			l.Done = append(l.Done, "uplink")
			l.record(now, "uplink", "skipped: "+keepUplink)
			return ""
		}
		return "uplink"
	case elapsed >= healTunnelAfter && !slices.Contains(l.Done, "wireguard"):
		return "wireguard"
	case elapsed >= healRestartAfter && l.RestartOwner == "":
		if !slices.Contains(l.Done, "restart") {
			l.Done = append(l.Done, "restart")
			l.record(now, "unowned", "nothing on this machine owns its restart (restart-owner); a person restarts it if it needs one")
		}
		return ""
	case elapsed >= healRestartAfter && (l.Restart == nil || now.Sub(time.Unix(l.Restart.At, 0)) >= l.restartWait()):
		return "restart"
	}
	return ""
}

// heard keeps what the node knows of Station API: answered at reached (zero:
// not yet), asked at all (a node without station-api.json is not).
func (l *link) heard(asked bool, reached, now, started time.Time) {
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
	return min(healRestartFirst<<(l.Restarts-1), healRestartLast)
}

func (l *link) record(now time.Time, step, result string) {
	log.Printf("link: %s: %s", step, result)
	l.Actions = append(l.Actions, healAction{At: now.Unix(), Step: step, Result: result})
	l.Actions = l.Actions[max(0, len(l.Actions)-healActions):]
}

// healer keeps the file and takes the steps.
type healer struct {
	path    string
	started time.Time
	link
}

func newHealer(path string, now time.Time) *healer {
	h := &healer{path: path, started: now, link: link{State: "up", Since: now.Unix()}}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &h.link); err != nil {
			log.Printf("link: %s is unreadable, starting afresh: %v", path, err)
		}
	}
	return h
}

// pass reads the tunnel and takes the step it calls for. current is nil when
// the device is not there.
func (h *healer) pass(d *desired, current *wgtypes.Device, now time.Time) {
	var dialled []net.IP
	watched := map[wgtypes.Key]bool{}
	for _, p := range d.peers {
		if p.Endpoint != nil {
			dialled = append(dialled, p.Endpoint.IP)
			watched[p.PublicKey] = true
		}
	}
	if len(dialled) == 0 || now.Sub(h.started) < handshakeAge {
		return // a hub, or too soon after this program started to tell
	}
	askedAPI.Lock()
	url, reached := askedAPI.url, askedAPI.reached
	askedAPI.Unlock()
	h.heard(url != "", reached, now, h.started)
	if peer, ok := peerTo(url, d); ok {
		watched = map[wgtypes.Key]bool{peer: true}
	}
	answered := current != nil && slices.ContainsFunc(current.Peers, func(p wgtypes.Peer) bool {
		return watched[p.PublicKey] && now.Sub(p.LastHandshakeTime) < handshakeAge
	})
	keepUplink, whole := uplinkState(dialled[0])
	if whole != "" && answered {
		h.Uplink = whole // whole and answered, it is the one remembered
	}
	declared, _ := os.ReadFile(filepath.Join(filepath.Dir(h.path), "restart-owner"))
	h.RestartOwner = string(bytes.TrimSpace(declared))
	if step := h.next(answered, now, keepUplink); step != "" {
		h.take(step, d.Interface, now)
	}
	data, err := json.Marshal(h.link)
	if err == nil {
		err = replaceFile(h.path, bytes.NewReader(data), 0644)
	}
	if err != nil {
		log.Printf("link: keep %s: %v", h.path, err)
	}
}

// take does one step of next's, or asks for it, and records what came of it.
func (h *healer) take(step, device string, now time.Time) {
	switch step {
	case "uplink":
		h.record(now, step, uplinkAgain(h.Uplink))
	case "wireguard":
		h.record(now, step, deviceAgain(device))
	case "restart":
		h.Restarts++
		id := 1
		if h.Restart != nil {
			id = h.Restart.ID + 1
		}
		since := time.Unix(h.Since, 0).UTC().Format(time.RFC3339)
		h.Restart = &restartRequest{ID: id, At: now.Unix(), Why: "the tunnel has not answered since " + since}
		h.record(now, step, fmt.Sprintf("restart %d asked of %s (the next no sooner than %s later)",
			id, h.RestartOwner, h.restartWait()))
	}
	h.Done = append(h.Done, step)
}

// uplinkState says why the uplink is to be kept as it is ("" when it is not)
// and names the uplink when it is whole: the hub has a route through a link
// that has an IPv4 address.
func uplinkState(hub net.IP) (keepUplink, whole string) {
	if routes, err := netlink.RouteGet(hub); err == nil && len(routes) > 0 {
		if uplink, err := netlink.LinkByIndex(routes[0].LinkIndex); err == nil {
			addresses, err := netlink.AddrList(uplink, netlink.FAMILY_V4)
			if name := uplink.Attrs().Name; err == nil && len(addresses) > 0 {
				return fmt.Sprintf("%s has its address and a route to %s", name, hub), name
			}
		}
	}
	if _, err := os.Stat(vendorMark); err == nil {
		// Taking the uplink down and up moves the machine's own network (a
		// robot's x86 and its Orin talk over it): not under its vendor. A Run
		// that uses the machine is no reason: RLark's repairs wait for no Run.
		return "the vendor holds the machine", ""
	}
	return "", ""
}

// askedAPI is what the node's own asking (askStationAPI) last saw: Station
// API's address and when it last answered, whatever it answered.
var askedAPI struct {
	sync.Mutex
	url     string
	reached time.Time
}

// peerTo is the peer whose allowed addresses hold Station API's.
func peerTo(url string, d *desired) (wgtypes.Key, bool) {
	parsed, err := neturl.Parse(url)
	if err != nil || parsed.Hostname() == "" {
		return wgtypes.Key{}, false
	}
	addresses, err := net.LookupIP(parsed.Hostname())
	if err != nil {
		return wgtypes.Key{}, false
	}
	for _, p := range d.peers {
		for _, allowed := range p.AllowedIPs {
			for _, address := range addresses {
				if allowed.Contains(address) {
					return p.PublicKey, true
				}
			}
		}
	}
	return wgtypes.Key{}, false
}

// uplinkAgain takes the uplink up again through whatever manages it, so its
// address and routes come back as that manager has them: NetworkManager
// (robots, workstations), systemd-networkd, else the link itself down and up.
func uplinkAgain(name string) string {
	if name == "" {
		return "skipped: the uplink was never seen"
	}
	for _, command := range [][]string{{"nmcli", "device", "up", name}, {"networkctl", "reconfigure", name}} {
		if _, err := exec.LookPath(command[0]); err != nil {
			continue
		}
		output, err := exec.Command(command[0], command[1:]...).CombinedOutput()
		if err == nil {
			return fmt.Sprintf("%s: %s", command[0], bytes.TrimSpace(output))
		}
		log.Printf("link: %v: %v: %s", command, err, bytes.TrimSpace(output))
	}
	l, err := netlink.LinkByName(name)
	if err == nil {
		err = netlink.LinkSetDown(l)
	}
	if err == nil {
		err = netlink.LinkSetUp(l)
	}
	if err != nil {
		return fmt.Sprintf("%s down and up: %v", name, err)
	}
	return name + " down and up"
}

// deviceAgain removes the WireGuard device this program made; the pass that
// follows makes it anew from the document.
func deviceAgain(name string) string {
	l, err := netlink.LinkByName(name)
	var notFound netlink.LinkNotFoundError
	switch {
	case errors.As(err, &notFound):
		return "no device to make anew"
	case err != nil:
		return err.Error()
	case l.Type() != "wireguard" || l.Attrs().Alias != owner:
		return fmt.Sprintf("%s is not this program's", name)
	}
	if err := netlink.LinkDel(l); err != nil {
		return err.Error()
	}
	dialling = redial{}
	return name + " removed, made anew by this pass"
}
