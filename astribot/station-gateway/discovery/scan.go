package discovery

import (
	"cmp"
	"context"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// siteScan is one look through the site's networks. hardware tells an
// address's hardware address as the neighbour table has it, "" for none.
type siteScan struct {
	*site
	attached []netip.Prefix
	hardware func(string) string
}

// scan returns the hosts of the ranges and attached networks that show a
// host key looked for. A silent address holds a slot for the dial's second:
// 128 slots scan three empty /22 in about 25 s and keep the kernel's
// unresolved neighbours under its table's default 1024.
func (s *site) scan(ctx context.Context, attached []netip.Prefix, hardware func(string) string,
	own ...netip.Addr) ([]nodeapi.Host, error) {
	networks, err := s.networks(attached)
	if err != nil {
		return nil, err
	}
	look := siteScan{s, attached, hardware}
	found := []nodeapi.Host{}
	var mu sync.Mutex
	var group sync.WaitGroup
	slots := make(chan struct{}, 128)
	for _, target := range s.scanTargets(networks, own) {
		select {
		case <-ctx.Done():
		case slots <- struct{}{}:
		}
		if ctx.Err() != nil {
			break
		}
		group.Add(1)
		go func() {
			defer func() { <-slots; group.Done() }()
			if host, ok := look.probe(ctx, target); ok {
				mu.Lock()
				found = append(found, host)
				mu.Unlock()
			}
		}()
	}
	group.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(found, byKnownKeyThenAddress)
	return found, nil
}

type scanTarget struct {
	address netip.Addr
	port    int
}

// scanTargets are the ports to look at of every address that is not the hub's own.
func (s *site) scanTargets(networks []netip.Prefix, own []netip.Addr) []scanTarget {
	ports := slices.Clone(s.Ports)
	if s.IncludeUnclassified {
		for _, port := range s.sshPorts() {
			if !slices.Contains(ports, port) {
				ports = append(ports, port)
			}
		}
	}
	var targets []scanTarget
	for _, address := range addresses(networks) {
		if slices.Contains(own, address) {
			continue
		}
		for _, port := range ports {
			targets = append(targets, scanTarget{address, port})
		}
	}
	return targets
}

// probe reads the host key at the target and says whether the host is one looked for.
func (s siteScan) probe(ctx context.Context, target scanTarget) (nodeapi.Host, bool) {
	observed := hostKey(ctx, net.JoinHostPort(target.address.String(), strconv.Itoa(target.port)), hostKeyAlgorithms)
	known := slices.Contains(s.HostKeys, observed.Fingerprint)
	if observed.Fingerprint == "" || (!known && !s.IncludeUnclassified) {
		return nodeapi.Host{}, false
	}
	mac := s.hardware(target.address.String())
	// On a network the hub is directly attached to, any other machine has a
	// hardware address in the neighbour table; behind a router, it has none.
	if mac == "" && slices.ContainsFunc(s.attached, func(prefix netip.Prefix) bool { return prefix.Contains(target.address) }) {
		return nodeapi.Host{}, false
	}
	return nodeapi.Host{Address: target.address.String(), Port: target.port, MAC: mac, HostKey: observed.Fingerprint,
		HostKeyAlgorithm: observed.Algorithm, Banner: observed.Banner, Unclassified: !known}, true
}

func byKnownKeyThenAddress(a, b nodeapi.Host) int {
	if a.Unclassified != b.Unclassified {
		if a.Unclassified {
			return 1
		}
		return -1
	}
	return cmp.Or(strings.Compare(a.Address, b.Address), a.Port-b.Port)
}
