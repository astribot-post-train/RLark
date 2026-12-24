// Package discovery is what a hub does on its site's own network for the
// management plane: it looks for machines there and relays connections to them.
package discovery

import (
	"context"
	"net"
	"strconv"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// site is what the document declares of the hub's own network.
type site tunneldoc.Discovery

// Document is what the node's configuration says at this moment: the
// discovery it declares, nil for none, and the node's tunnel address.
type Document func() (declared *tunneldoc.Discovery, address string)

// sshPorts are where machines without a known host key are looked for and
// reached: port 22 unless the document names others.
func (s *site) sshPorts() []int {
	if len(s.SSHPorts) == 0 {
		return []int{22}
	}
	return s.SSHPorts
}

// Run keeps the management relay available and checks for administrator
// requests. Network probes run only for an outstanding operation.
func Run(document Document, api *stationapi.Client) {
	var relay relayService
	var last scanAttempt
	const waiting = "waiting for a scan request"
	said := statelog.Last(waiting)
	for ; ; time.Sleep(10 * time.Second) {
		discovery, address := document()
		declared, at := (*site)(discovery), ""
		if declared != nil {
			at = net.JoinHostPort(address, strconv.Itoa(declared.RelayPort))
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
