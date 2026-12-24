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
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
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
	healSettled      = 30 * time.Minute           // up this long: the restarts before are forgotten
	vendorMark       = "/run/rlark/in-use/vendor" // there while the vendor holds the machine
)

// healer keeps link.json and takes its steps.
type healer struct {
	path    string
	api     *stationClient
	started time.Time
	// dialling is of the device the node has now: one made anew starts afresh.
	dialling redial
	link
}

func newHealer(path string, api *stationClient, now time.Time) *healer {
	h := &healer{path: path, api: api, started: now, link: link{Link: nodeapi.Link{State: "up", Since: now.Unix()}}}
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
	dialled := d.dialled()
	if len(dialled) == 0 || now.Sub(h.started) < handshakeAge {
		return // a hub, or too soon after this program started to tell
	}
	hub := dialled[0].Endpoint.IP
	url, reached := h.api.lastAsked()
	h.heard(url != "", reached, now, h.started)
	answered := current != nil && tunnelAnswers(d, current, url, now)
	whole := wholeUplink(hub)
	if whole != "" && answered {
		h.Uplink = whole // whole and answered, it is the one remembered
	}
	h.RestartOwner = restartOwner(filepath.Dir(h.path))
	h.observe(answered, now)
	if step := h.step(now); step != "" {
		h.take(step, d.Interface, uplinkKept(whole, hub), now)
	}
	data, _ := json.Marshal(h.link)
	if err := replaceFile(h.path, bytes.NewReader(data), 0644); err != nil {
		log.Printf("link: keep %s: %v", h.path, err)
	}
}

// tunnelAnswers is whether the peer on the way to Station API at url has
// answered within handshakeAge; any peer the node dials when none is.
func tunnelAnswers(d *desired, current *wgtypes.Device, url string, now time.Time) bool {
	onTheWay, known := peerTo(url, d)
	return slices.ContainsFunc(current.Peers, func(p wgtypes.Peer) bool {
		watched := d.dials(p.PublicKey)
		if known {
			watched = p.PublicKey == onTheWay
		}
		return watched && now.Sub(p.LastHandshakeTime) < handshakeAge
	})
}

// robotOwner is the Addon that restarts an S1U: a machine it owns is a robot.
const robotOwner = "s1u-robot"

// restartOwner is what restarts this machine, as the file beside the node's
// key names it; "" is a person.
func restartOwner(directory string) string {
	declared, _ := os.ReadFile(filepath.Join(directory, "restart-owner"))
	return string(bytes.TrimSpace(declared))
}

// take does the step, or asks for it, and records what came of it.
// keepUplink, when not "", is why the uplink is not taken up again.
func (h *healer) take(step, device, keepUplink string, now time.Time) {
	switch {
	case step == stepUplink && keepUplink != "":
		h.record(now, step, "skipped: "+keepUplink)
	case step == stepUplink:
		h.record(now, step, uplinkAgain(h.Uplink))
	case step == stepWireguard:
		h.record(now, step, h.deviceAgain(device))
	case step == stepRestart && h.RestartOwner == "":
		h.record(now, "unowned", "nothing on this machine owns its restart (restart-owner); a person restarts it if it needs one")
	case step == stepRestart:
		h.askRestart(now)
	}
	h.Done = append(h.Done, step)
}

func (h *healer) askRestart(now time.Time) {
	h.Restarts++
	id := 1
	if h.Restart != nil {
		id = h.Restart.ID + 1
	}
	since := time.Unix(h.Since, 0).UTC().Format(time.RFC3339)
	h.Restart = &nodeapi.LinkRestart{ID: id, At: now.Unix(), Why: "the tunnel has not answered since " + since}
	h.record(now, stepRestart, fmt.Sprintf("restart %d asked of %s (the next no sooner than %s later)",
		id, h.RestartOwner, h.restartWait()))
}

// wholeUplink names the uplink the hub has a route through when that has an
// IPv4 address, "" otherwise.
func wholeUplink(hub net.IP) string {
	routes, err := netlink.RouteGet(hub)
	if err != nil || len(routes) == 0 {
		return ""
	}
	uplink, err := netlink.LinkByIndex(routes[0].LinkIndex)
	if err != nil {
		return ""
	}
	if addresses, err := netlink.AddrList(uplink, netlink.FAMILY_V4); err != nil || len(addresses) == 0 {
		return ""
	}
	return uplink.Attrs().Name
}

// uplinkKept says why the uplink is to be kept as it is, "" when it is not.
func uplinkKept(whole string, hub net.IP) string {
	if whole != "" {
		return fmt.Sprintf("%s has its address and a route to %s", whole, hub)
	}
	if _, err := os.Stat(vendorMark); err == nil {
		// Taking the uplink down and up moves the machine's own network (a
		// robot's x86 and its Orin talk over it): not under its vendor. A Run
		// that uses the machine is no reason: RLark's repairs wait for no Run.
		return "the vendor holds the machine"
	}
	return ""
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
		if slices.ContainsFunc(p.AllowedIPs, func(allowed net.IPNet) bool { return slices.ContainsFunc(addresses, allowed.Contains) }) {
			return p.PublicKey, true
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
func (h *healer) deviceAgain(name string) string {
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
	h.dialling = redial{}
	return name + " removed, made anew by this pass"
}
