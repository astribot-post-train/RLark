// Package discovery is what a hub does on its site's own network for the
// management plane: it looks for machines there and relays connections to them.
package discovery

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// site is what the document declares of the hub's own network.
type site struct {
	*tunneldoc.Discovery
	ranges   []netip.Prefix // Ranges as their networks
	badRange error          // fails the scan and the relay
}

// sshPorts are where machines without a known host key are looked for and
// reached: port 22 unless the document names others.
func (s *site) sshPorts() []int {
	if len(s.SSHPorts) == 0 {
		return []int{22}
	}
	return s.SSHPorts
}

// Run keeps the management relay available and checks for administrator
// requests, as the latest document has it (nil: none is read yet). Network
// probes run only for an outstanding operation.
func Run(latest func() *config.Desired, api *stationapi.Client) {
	var relay relayService
	var last scanAttempt
	const waiting = "waiting for a scan request"
	said := statelog.Last(waiting)
	for ; ; time.Sleep(10 * time.Second) {
		var declared *site
		at := ""
		if d := latest(); d != nil && d.Discovery != nil {
			declared = siteOf(d.Discovery)
			at = net.JoinHostPort(d.Address.IP.String(), strconv.Itoa(declared.RelayPort))
		}
		err := relay.follow(declared, at)
		if err == nil && declared != nil {
			err = last.run(api.AskAsHub, func(ctx context.Context) ([]nodeapi.Host, error) {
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
