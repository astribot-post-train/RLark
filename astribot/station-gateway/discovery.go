package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// discovery is what a hub looks for on its site's own network, and what it
// lets the management plane reach there.
type discovery tunneldoc.Discovery

// networks are where the hub looks and what its relay reaches: the declared
// ranges and the networks it is attached to. The SiteNetwork takes any text as
// a range; a bad one fails the scan and the relay here, not the document: the
// site's tunnels go through this hub.
func (d *discovery) networks(attached []netip.Prefix) ([]netip.Prefix, error) {
	all := slices.Clone(attached)
	for _, text := range d.Ranges {
		prefix, err := netip.ParsePrefix(text)
		address := prefix.Addr()
		local := address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast()
		if err != nil || !address.Is4() || !local || prefix.Bits() < 22 {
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
func discover(read func() *desired, api *stationapi.Client) {
	var relay relayService
	var attempt discoveryAttempt
	const waiting = "waiting for a scan request"
	said := statelog.Last(waiting)
	for ; ; time.Sleep(10 * time.Second) {
		d := read()
		var declared *discovery
		at := ""
		if d != nil && d.Discovery != nil {
			declared = (*discovery)(d.Discovery)
			at = net.JoinHostPort(d.address.IP.String(), strconv.Itoa(declared.RelayPort))
		}
		err := relay.follow(declared, at)
		if err == nil && declared != nil {
			err = attempt.run(api.AskAsHub, func(ctx context.Context) ([]nodeapi.Host, error) {
				return declared.scan(ctx, attached(), neighbour, ownAddresses()...)
			})
		}
		state := waiting
		if err != nil {
			state = err.Error()
		}
		said.Say("discovery: ", state)
	}
}
