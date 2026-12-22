package main

import (
	"cmp"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// discovery is what a hub looks for on its site's own network, and what it
// lets the management plane reach there (astribot/station/network, Discovery).
type discovery struct {
	Ranges              []string `json:"ranges"`
	IntervalSeconds     int      `json:"intervalSeconds"`
	Ports               []int    `json:"ports"`
	HostKeys            []string `json:"hostKeys"`
	IncludeUnclassified bool     `json:"includeUnclassified,omitempty"`
	SSHPorts            []int    `json:"sshPorts,omitempty"`
	RelayToken          string   `json:"relayToken,omitempty"`
	RelayPort           int      `json:"relayPort"`
	RelayFrom           string   `json:"relayFrom"`
}

func (d *discovery) validate() error {
	if d.RelayToken != "" {
		decoded, err := base64.StdEncoding.DecodeString(d.RelayToken)
		if err != nil || len(decoded) != 32 || base64.StdEncoding.EncodeToString(decoded) != d.RelayToken {
			return errors.New("invalid discovery relay token")
		}
	}
	if len(d.SSHPorts) > 4 {
		return errors.New("at most four unclassified SSH ports are allowed")
	}
	for i, port := range d.SSHPorts {
		if port < 1 || port > 65535 || slices.Contains(d.SSHPorts[:i], port) {
			return errors.New("invalid or duplicate unclassified SSH port")
		}
	}
	return nil
}

// networks are where the hub looks and what its relay reaches: the declared
// ranges and the networks it is attached to.
func (d *discovery) networks(attached []netip.Prefix) ([]netip.Prefix, error) {
	all := slices.Clone(attached)
	for _, text := range d.Ranges {
		prefix, err := netip.ParsePrefix(text)
		if err != nil || !prefix.Addr().Is4() || prefix.Bits() < 22 ||
			(!prefix.Addr().IsPrivate() && !prefix.Addr().IsLoopback() && !prefix.Addr().IsLinkLocalUnicast()) {
			return nil, fmt.Errorf("discovery range %q is not an IPv4 prefix of /22 or smaller", text)
		}
		all = append(all, prefix.Masked())
	}
	return all, nil
}

// sshPorts are where machines without a known host key are looked for and
// reached: port 22 unless the document names others.
func (d *discovery) sshPorts() []int {
	if len(d.SSHPorts) == 0 {
		return []int{22}
	}
	return d.SSHPorts
}

// discover keeps the management relay available and checks for administrator
// requests. Network probes run only for an outstanding operation.
func discover(read func() *desired, directory string, key wgtypes.Key) {
	var serving *discovery
	var listener net.Listener
	var attempt discoveryAttempt
	const waiting = "waiting for a scan request"
	said := lastSaid(waiting)
	for ; ; time.Sleep(10 * time.Second) {
		d := read()
		var declared *discovery
		at := ""
		if d != nil && d.Discovery != nil {
			declared = d.Discovery
			at = net.JoinHostPort(d.address.IP.String(), strconv.Itoa(declared.RelayPort))
		}
		if listener != nil && (listener.Addr().String() != at || !reflect.DeepEqual(serving, declared)) {
			_ = listener.Close()
			listener = nil
		}
		state := ""
		if declared != nil && listener == nil {
			var err error
			if listener, err = net.Listen("tcp", at); err != nil {
				state = fmt.Sprintf("the relay cannot listen at %s: %v", at, err)
			} else {
				serving = declared
				go declared.serve(listener)
			}
		}
		if listener != nil {
			if err := attempt.poll(declared, directory, key); err != nil {
				state = err.Error()
			}
		}
		said.say("discovery: ", cmp.Or(state, waiting))
	}
}
