package wireguard

import (
	"fmt"
	"log"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func Read(name string) (*wgtypes.Device, error) {
	client, err := wgctrl.New()
	if err != nil {
		return nil, fmt.Errorf("open wireguard: %w", err)
	}
	defer client.Close()
	device, err := client.Device(name)
	if err != nil {
		return nil, fmt.Errorf("read wireguard device: %w", err)
	}
	return device, nil
}

// deviceConfig returns only what differs from the kernel device. An unchanged
// peer is not sent at all, so adding or removing one node never touches the
// sessions of the others; a peer without a configured endpoint keeps the one
// the kernel learned.
func deviceConfig(d *config.Desired, key wgtypes.Key, current *wgtypes.Device) (wgtypes.Config, bool) {
	var cfg wgtypes.Config
	if current.PrivateKey != key {
		cfg.PrivateKey = &key
	}
	if d.ListenPort != 0 && current.ListenPort != d.ListenPort {
		cfg.ListenPort = &d.ListenPort
	}
	prefixesOf := func(ips []net.IPNet) string {
		texts := make([]string, 0, len(ips))
		for _, ip := range ips {
			texts = append(texts, ip.String())
		}
		slices.Sort(texts)
		return strings.Join(texts, ",")
	}
	existing := make(map[wgtypes.Key]wgtypes.Peer, len(current.Peers))
	for _, p := range current.Peers {
		existing[p.PublicKey] = p
	}
	for _, want := range d.Peers {
		got, ok := existing[want.PublicKey]
		endpointMoved := want.Endpoint != nil && (got.Endpoint == nil || want.Endpoint.String() != got.Endpoint.String())
		keepaliveChanged := *want.PersistentKeepaliveInterval != got.PersistentKeepaliveInterval
		prefixesChanged := prefixesOf(want.AllowedIPs) != prefixesOf(got.AllowedIPs)
		if !ok || endpointMoved || keepaliveChanged || prefixesChanged {
			cfg.Peers = append(cfg.Peers, want)
		}
	}
	for _, got := range current.Peers {
		if !slices.ContainsFunc(d.Peers, func(p wgtypes.PeerConfig) bool { return p.PublicKey == got.PublicKey }) {
			cfg.Peers = append(cfg.Peers, wgtypes.PeerConfig{PublicKey: got.PublicKey, Remove: true})
		}
	}
	return cfg, cfg.PrivateKey != nil || cfg.ListenPort != nil || len(cfg.Peers) > 0
}

// redial is what a node without a listen port of its own remembers between
// passes. A NAT entry that outlived a restart can stop carrying answers while
// both ends keep it alive, so the node takes another port when a dialled peer
// does not answer: after half a minute, then twice as long each time.
type redial struct {
	since time.Time
	wait  time.Duration
}

const (
	redialFirst   = 30 * time.Second
	redialLongest = 16 * time.Minute
	// HandshakeAge is how long after its last handshake a peer still counts as answering.
	HandshakeAge = 3 * time.Minute
)

func Answers(p wgtypes.Peer, now time.Time) bool {
	return now.Sub(p.LastHandshakeTime) <= HandshakeAge
}

func (r *redial) due(d *config.Desired, current *wgtypes.Device, now time.Time) bool {
	unanswered := slices.ContainsFunc(current.Peers, func(p wgtypes.Peer) bool {
		return d.Dials(p.PublicKey) && !Answers(p, now)
	})
	if !unanswered || r.since.IsZero() {
		r.since, r.wait = now, redialFirst
		return false
	}
	if now.Sub(r.since) < r.wait {
		return false
	}
	r.since, r.wait = now, min(2*r.wait, redialLongest)
	return true
}

// configureDevice sends the kernel device what differs from d. A node that
// dials and listens on no port of its own takes another port when redial is
// due, and nudges every peer that answers so that it learns the new port.
func (i *Interface) configureDevice(d *config.Desired) error {
	current, err := Read(d.Interface)
	if err != nil {
		return err
	}
	change, changed := deviceConfig(d, i.Key, current)
	otherPort := d.ListenPort == 0 && i.redial.due(d, current, time.Now())
	if otherPort {
		log.Printf("a dialled peer has not answered from port %d: taking another port", current.ListenPort)
		change.ListenPort, changed = new(int), true
	}
	if !changed {
		return nil
	}
	client, err := wgctrl.New()
	if err != nil {
		return fmt.Errorf("open wireguard: %w", err)
	}
	defer client.Close()
	if err = client.ConfigureDevice(d.Interface, change); err != nil {
		return fmt.Errorf("configure wireguard: %w", err)
	}
	if otherPort {
		nudge(d, current)
	}
	return nil
}

// nudge sends every peer that answers a packet through the tunnel. A peer
// learns the node's new port from the next packet it gets; what it sends
// meanwhile goes to the old.
func nudge(d *config.Desired, current *wgtypes.Device) {
	for _, p := range d.Peers {
		answers := func(seen wgtypes.Peer) bool { return seen.PublicKey == p.PublicKey && Answers(seen, time.Now()) }
		if !slices.ContainsFunc(current.Peers, answers) {
			continue
		}
		if conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: p.AllowedIPs[0].IP, Port: 9}); err == nil {
			conn.Write([]byte{0})
			conn.Close()
		}
	}
}
