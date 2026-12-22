package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/crypto/ssh"
)

// discoveredHost is a host that showed the host key of a machine that has
// not joined. Nothing but its key was asked of it.
type discoveredHost struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	// MAC is the host's hardware address: what stays when its lease changes.
	// Empty for a host behind a router (a declared range the hub is not on).
	MAC              string `json:"mac"`
	HostKey          string `json:"host_key"`
	HostKeyAlgorithm string `json:"host_key_algorithm,omitempty"`
	Banner           string `json:"ssh_banner,omitempty"`
	Unclassified     bool   `json:"unclassified,omitempty"`
}

// virtualLinks are the beginnings of the names of the interfaces whose
// networks are not the site's: its tunnel, and those of containers and of
// the cluster's own pod and service networks.
var virtualLinks = []string{"st-", "docker", "br-", "cali", "cni", "flannel", "vxlan", "tunl", "veth", "kube-ipvs"}

// attachedOf returns the private IPv4 networks of the interfaces, so a robot
// on any network the hub is on is found without declaring it. Public networks
// are strangers' and not looked at; one wider than /22 is looked at in the
// /22 around the hub's own address.
func attachedOf(interfaces map[string][]netip.Prefix) []netip.Prefix {
	var networks []netip.Prefix
	for name, assigned := range interfaces {
		if slices.ContainsFunc(virtualLinks, func(start string) bool { return strings.HasPrefix(name, start) }) {
			continue
		}
		for _, prefix := range assigned {
			if address := prefix.Addr(); address.Is4() && address.IsPrivate() {
				networks = append(networks, netip.PrefixFrom(address, max(prefix.Bits(), 22)).Masked())
			}
		}
	}
	slices.SortFunc(networks, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return slices.Compact(networks)
}

// attached returns the IPv4 networks of the interfaces that are up.
func attached() []netip.Prefix {
	links, _ := net.Interfaces()
	interfaces := map[string][]netip.Prefix{}
	for _, link := range links {
		if link.Flags&net.FlagUp == 0 {
			continue
		}
		assigned, _ := link.Addrs()
		for _, entry := range assigned {
			if network, ok := entry.(*net.IPNet); ok {
				address, _ := netip.AddrFromSlice(network.IP)
				bits, _ := network.Mask.Size()
				interfaces[link.Name] = append(interfaces[link.Name], netip.PrefixFrom(address.Unmap(), bits))
			}
		}
	}
	return attachedOf(interfaces)
}

// ownAddresses are the IPv4 addresses of the host's own interfaces, which are
// never another machine on the site's network.
func ownAddresses() []netip.Addr {
	var own []netip.Addr
	entries, _ := net.InterfaceAddrs()
	for _, entry := range entries {
		if network, ok := entry.(*net.IPNet); ok {
			if address, ok := netip.AddrFromSlice(network.IP); ok && address.Unmap().Is4() {
				own = append(own, address.Unmap())
			}
		}
	}
	return own
}

// addresses are the host addresses of the networks, each once.
func addresses(networks []netip.Prefix) []netip.Addr {
	var all []netip.Addr
	for _, prefix := range networks {
		var hosts []netip.Addr
		for address := prefix.Addr(); prefix.Contains(address); address = address.Next() {
			hosts = append(hosts, address)
		}
		if prefix.Bits() < 31 { // the network's own and its broadcast address
			hosts = hosts[1 : len(hosts)-1]
		}
		all = append(all, hosts...)
	}
	slices.SortFunc(all, netip.Addr.Compare)
	return slices.Compact(all)
}

// errKeyRead ends an SSH handshake as soon as the host has shown its key:
// before the client would name an account or send anything to prove one.
var errKeyRead = errors.New("the host key is read")

type sshObservation struct {
	Banner      string
	Algorithm   string
	Fingerprint string
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// hostKey returns the banner and host key the host at the address shows,
// empty if none answers there in time. The host is not asked to authenticate
// anybody.
func hostKey(ctx context.Context, address string, algorithms []string) sshObservation {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return sshObservation{}
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	reader := bufio.NewReaderSize(conn, 512)
	banner, err := reader.ReadSlice('\n')
	if err != nil || len(banner) > 255 || !strings.HasPrefix(string(banner), "SSH-") {
		return sshObservation{}
	}
	observed := sshObservation{Banner: strings.TrimSpace(string(banner))}
	if len(observed.Banner) > 200 {
		observed.Banner = observed.Banner[:200]
	}
	replay := bufio.NewReader(io.MultiReader(strings.NewReader(string(banner)), reader))
	config := &ssh.ClientConfig{HostKeyAlgorithms: algorithms,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			observed.Algorithm = key.Type()
			observed.Fingerprint = ssh.FingerprintSHA256(key)
			return errKeyRead
		}}
	_, _, _, _ = ssh.NewClientConn(bufferedConn{Conn: conn, reader: replay}, address, config)
	return observed
}

// hostKeyAlgorithms are the kinds of host key a scanned host may show.
var hostKeyAlgorithms = []string{
	ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
	ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
}

// siteScan is one look through the site's networks. hardware tells an
// address's hardware address as the neighbour table has it, "" for none.
type siteScan struct {
	*discovery
	attached []netip.Prefix
	hardware func(string) string
}

// scan returns the hosts of the ranges and attached networks that show a
// host key looked for. A silent address holds a slot for the dial's second:
// 128 slots scan three empty /22 in about 25 s and keep the kernel's
// unresolved neighbours under its table's default 1024.
func (d *discovery) scan(ctx context.Context, attached []netip.Prefix, hardware func(string) string,
	own ...netip.Addr) ([]discoveredHost, error) {
	networks, err := d.networks(attached)
	if err != nil {
		return nil, err
	}
	look := siteScan{d, attached, hardware}
	found := []discoveredHost{}
	var mu sync.Mutex
	var group sync.WaitGroup
	slots := make(chan struct{}, 128)
	for _, target := range d.scanTargets(networks, own) {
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
func (d *discovery) scanTargets(networks []netip.Prefix, own []netip.Addr) []scanTarget {
	ports := slices.Clone(d.Ports)
	if d.IncludeUnclassified {
		for _, port := range d.sshPorts() {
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
func (s siteScan) probe(ctx context.Context, target scanTarget) (discoveredHost, bool) {
	observed := hostKey(ctx, net.JoinHostPort(target.address.String(), strconv.Itoa(target.port)), hostKeyAlgorithms)
	known := slices.Contains(s.HostKeys, observed.Fingerprint)
	if observed.Fingerprint == "" || (!known && !s.IncludeUnclassified) {
		return discoveredHost{}, false
	}
	mac := s.hardware(target.address.String())
	// On a network the hub is directly attached to, any other machine has a
	// hardware address in the neighbour table; behind a router, it has none.
	if mac == "" && slices.ContainsFunc(s.attached, func(prefix netip.Prefix) bool { return prefix.Contains(target.address) }) {
		return discoveredHost{}, false
	}
	return discoveredHost{Address: target.address.String(), Port: target.port, MAC: mac, HostKey: observed.Fingerprint,
		HostKeyAlgorithm: observed.Algorithm, Banner: observed.Banner, Unclassified: !known}, true
}

func byKnownKeyThenAddress(a, b discoveredHost) int {
	if a.Unclassified != b.Unclassified {
		if a.Unclassified {
			return 1
		}
		return -1
	}
	return cmp.Or(strings.Compare(a.Address, b.Address), a.Port-b.Port)
}

// neighbour is the hardware address the kernel has learned for an address.
func neighbour(address string) string {
	neighbours, err := netlink.NeighList(0, netlink.FAMILY_V4)
	if err != nil {
		return ""
	}
	for _, entry := range neighbours {
		if entry.IP.String() == address && len(entry.HardwareAddr) == 6 {
			return entry.HardwareAddr.String()
		}
	}
	return ""
}
